"""No hardware, USB permissions or network required."""
import ctypes
import errno
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("agent", Path(__file__).with_name("xkvm-host-agent.py"))
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)
SAMPLE = {"ts": 100, "metrics": {"cpu": {"util": 7.5}}}


class TransportTest(unittest.TestCase):
    def setUp(self):
        self.find = self.enterContext(patch.object(agent, "find_usb", return_value=None))
        self.link = self.enterContext(patch.object(agent, "USBLink"))
        self.connect = self.enterContext(patch.object(agent.socket, "create_connection"))
        self.sender = agent.MetricsSender("board", 9101, None)
        self.addCleanup(self.sender.close)

    def test_fallback_and_recovery(self):
        self.assertEqual(self.sender.send(SAMPLE), "TCP")
        self.connect.return_value.sendall.assert_called_once_with(agent.encode_metrics(SAMPLE))
        self.find.return_value = ("device", "interface")
        self.sender.recheck = 0
        self.link.return_value.send.side_effect = [TimeoutError(), None, OSError("unplug")]
        self.assertEqual(self.sender.send(SAMPLE), "TCP")
        self.connect.return_value.close.assert_not_called()
        self.sender.recheck = 0
        self.assertEqual(self.sender.send(SAMPLE), "USB")
        self.connect.return_value.close.assert_called_once()
        self.assertEqual(self.sender.send(SAMPLE), "TCP")
        self.assertEqual(self.connect.call_count, 2)

    def test_usb_does_not_require_or_open_tcp(self):
        self.find.return_value = ("device", "interface")
        self.sender.addr = ""
        self.assertEqual(self.sender.send(SAMPLE), "USB")
        self.connect.assert_not_called()
        self.link.return_value.send.side_effect = OSError("unplug")
        with self.assertRaises(OSError):
            self.sender.send(SAMPLE)
        self.connect.assert_not_called()

    def test_neither_link(self):
        self.find.side_effect = PermissionError()
        self.connect.side_effect = ConnectionRefusedError()
        with self.assertRaises(ConnectionRefusedError):
            self.sender.send(SAMPLE)
        self.connect.assert_called_once()


class USBTest(unittest.TestCase):
    def test_discovery_excludes_probe_and_ambiguous_devices(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.object(agent, "USB_DEVICES", root))
        for index in range(3):
            dev = root / f"3-{index}"
            interface = root / f"{dev.name}:1.4"
            dev.mkdir()
            interface.mkdir()
            (dev / "serial").write_text(str(index))
            (interface / "interface").write_text(agent.USB_INTERFACE if index else "XKVM metrics probe")
            for name, value in [("Class", "ff"), ("SubClass", "58"), ("Protocol", "01")]:
                (interface / ("bInterface" + name)).write_text(value)
        self.assertIsNone(agent.find_usb("0"))
        self.assertEqual(agent.find_usb("2"), (dev, interface))
        with self.assertRaisesRegex(OSError, "multiple"):
            agent.find_usb(None)

    def test_dynamic_endpoints_and_receipt(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        (root / "busnum").write_text("3")
        (root / "devnum").write_text("11")
        (root / "bInterfaceNumber").write_text("04")
        for name, direction in [("03", "out"), ("85", "in")]:
            ep = root / ("ep_" + name)
            ep.mkdir()
            (ep / "bEndpointAddress").write_text(name)
            (ep / "direction").write_text(direction)
            (ep / "type").write_text("Bulk")
        frames = []
        def ioctl(fd, cmd, arg, mutate=False):
            if cmd == agent.USBDEVFS_CLAIMINTERFACE:
                return
            ep, length, _, pointer = agent.BULK.unpack(arg)
            if ep == 3:
                line = ctypes.string_at(pointer, length)
                self.assertTrue(line.endswith(b"\n"))
                frames.append(json.loads(line))
                return length
            self.assertEqual(ep, 0x85)
            if not frames:
                raise OSError(errno.ETIMEDOUT, "no stale ACK")
            response = agent.encode_metrics({"ack": frames[-1]["seq"] if len(frames)==1 else 0})
            ctypes.memmove(pointer, response, len(response))
            return len(response)

        with patch.object(agent.os, "open", return_value=55), patch.object(agent.os,"close") as close, \
                patch.object(agent.fcntl, "ioctl", ioctl):
            usb = agent.USBLink(root, root)
            usb.send(SAMPLE)
            self.assertEqual(frames[0]["metrics"], SAMPLE["metrics"])
            with self.assertRaisesRegex(OSError, "acknowledgement"):
                usb.send(SAMPLE)
            usb.close()
            close.assert_called_once_with(55)


if __name__ == "__main__":
    unittest.main()
