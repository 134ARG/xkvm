#!/usr/bin/env python3
"""One-shot Linux XKVM FunctionFS loopback; run on the controlled computer.

python3 scripts/probe_usb_metrics.py          # read-only checks
python3 scripts/probe_usb_metrics.py --run    # local and board sudo prompts

The second command briefly re-enumerates USB twice. Do not mount media,
change gadget settings or restart XKVM during the test. No agent or service
is installed. SSH carries setup and logs only, not the test messages.
"""

import ctypes
import fcntl
import json
import os
import re
import runpy
import secrets
import signal
import struct
import subprocess
import sys
import tempfile
import time
import zlib
from contextlib import ExitStack
from pathlib import Path

GADGET = Path("/sys/kernel/config/usb_gadget/xkvm")
CONFIG = GADGET / "configs/c.1"
UDC = GADGET / "UDC"
USB = Path("/sys/bus/usb/devices")
SSH = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
       "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=3"]
NAME = "xkvmprobe"
FUNCTION = GADGET / "functions" / ("ffs." + NAME)
LINK = CONFIG / FUNCTION.name
INTERFACE = [0xFF, 0x58, 0x01]
COUNT = 32
TIMEOUT = 25


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def read(path):
    return path.read_text().strip()


def check_media():
    for lun in GADGET.glob("functions/mass_storage.*/lun.*/file"):
        require(not read(lun), "eject virtual media before probing USB")


def check_board():
    udc = read(UDC)
    controller = Path("/sys/class/udc") / udc
    require(udc and read(controller / "state") == "configured",
            "XKVM is not connected to a configured USB host")
    require(read(controller / "current_speed") == "high-speed",
            "this probe expects a USB 2.0 high-speed link")
    require(not FUNCTION.exists() and not LINK.is_symlink(), "probe already present")
    check_media()
    ids = [read(GADGET / name) for name in ("idVendor", "idProduct")]
    serial = read(GADGET / "strings/0x409/serialnumber")
    require(serial, "cannot identify the board without its USB serial")
    return udc, [int(x, 16) for x in ids] + [serial]


def descriptors():
    # V2 header, followed by the full- and high-speed descriptor sets.
    def speed(packet):
        interface = bytes([9, 4, 0, 0, 2, *INTERFACE, 1])
        return interface + b"".join(
            struct.pack("<BBBBHB", 7, 5, address, 2, packet, 0)
            for address in (0x01, 0x82)
        )

    data = speed(64) + speed(512)
    strings = b"XKVM metrics probe\0"
    return (struct.pack("<5I", 3, 20 + len(data), 3, 3, 3) + data,
            struct.pack("<4IH", 2, 18 + len(strings), 1, 1, 0x409) + strings)


def write(fd, data):
    require(os.write(fd, data) == len(data), "short FunctionFS write")


def lines(fd):
    # Bulk transfers are not records. A line can span packets and a packet
    # can include several lines. Read one max packet even for exact multiples.
    pending = bytearray()
    while True:
        data = os.read(fd, 512)
        require(data, "USB disconnected")
        pending.extend(data)
        while b"\n" in pending:
            end = pending.index(10) + 1
            yield bytes(pending[:end])
            del pending[:end]
        require(len(pending) < 4096, "missing JSON delimiter")


def ack(line, seq):
    return json.dumps([seq, len(line), zlib.crc32(line)]).encode() + b"\n"


def receive(out_fd, in_fd):
    for seq, line in enumerate(lines(out_fd)):
        obj = json.loads(line)
        if seq == COUNT:
            require(obj == {"done": COUNT}, "missing host confirmation")
            return
        require(obj["seq"] == seq and "util" in obj["metrics"]["cpu"], "bad metrics")
        write(in_fd, ack(line, seq))


def board():
    udc, _ = check_board()
    original = {p.name for p in CONFIG.iterdir() if p.is_symlink()}

    def interrupt(signum, _frame):
        raise InterruptedError(f"signal {signum} during USB test")

    def restore():
        if not read(UDC):
            UDC.write_text(udc + "\n")
        require(read(UDC) == udc and original == {p.name for p in CONFIG.iterdir() if p.is_symlink()},
                "check original XKVM UDC and config links")

    def unlink():
        if LINK.is_symlink() and LINK.resolve() == FUNCTION:
            if read(UDC) == udc:
                UDC.write_text("\n")
            LINK.unlink()

    signals = (signal.SIGHUP, signal.SIGTERM, signal.SIGINT, signal.SIGALRM)
    for sig in signals:
        signal.signal(sig, interrupt)

    # Prepare everything before the first disconnect. On teardown remove only
    # this function, close ep0 *after* unbinding, then re-bind the original UDC.
    with ExitStack() as stack:
        print("Board: preparing temporary FunctionFS endpoints", flush=True)
        stack.callback(restore)
        mount = Path(tempfile.mkdtemp(prefix="xkvm-ffs-", dir="/run"))
        stack.callback(mount.rmdir)
        FUNCTION.mkdir()
        stack.callback(FUNCTION.rmdir)
        subprocess.run(["mount", "-t", "functionfs", NAME, mount], check=True)
        stack.callback(subprocess.run, ["umount", mount], check=True)

        def endpoint(index):
            fd = os.open(mount / f"ep{index}", os.O_RDWR)
            stack.callback(os.close, fd)
            return fd

        control = endpoint(0)
        for blob in descriptors():
            write(control, blob)
        out_fd, in_fd = endpoint(1), endpoint(2)
        stack.callback(unlink)
        require(read(UDC) == udc, "UDC changed during setup")
        check_media()
        try:
            signal.alarm(TIMEOUT)
            print("Board: adding one bulk OUT/IN pair; auto-restore in at most "
                  f"{TIMEOUT}s of transfer time", flush=True)
            UDC.write_text("\n")
            LINK.symlink_to(FUNCTION)
            UDC.write_text(udc + "\n")
            print("Board: waiting for USB ENABLE", flush=True)
            # usb_functionfs_event: 8 bytes of setup, type, 3 bytes padding.
            while True:
                event = os.read(control, 12)
                require(len(event) == 12, "short FunctionFS event")
                if event[8] == 2:  # FUNCTIONFS_ENABLE
                    break
            print("Board: USB enabled, waiting for JSON", flush=True)
            receive(out_fd, in_fd)
            time.sleep(0.2)  # let the host release its interface
        finally:
            signal.alarm(0)
            for sig in signals:
                signal.signal(sig, signal.SIG_IGN)
    print(f"Board: {COUNT} JSON records verified, original gadget re-bound", flush=True)


def identity(device):
    return [int(read(device / f), 16) for f in ("idVendor", "idProduct")] + [read(device / "serial")]


def interfaces(device):
    return sorted(device.glob(device.name + ":*"))


def signature(interface):
    return [int(read(interface / ("bInterface" + field)), 16)
            for field in ("Class", "SubClass", "Protocol")]


def layout(device):
    result = []
    for i in interfaces(device):
        sig = signature(i)
        if sig != INTERFACE and not (i / "driver").is_symlink():
            return []  # Still enumerating, or an original driver failed to bind.
        result.append(sig)
    return result


def find_device(wanted):
    matches = []
    for path in USB.iterdir():
        try:
            if not (path / "idVendor").exists() or int(read(path / "idVendor"), 16) != wanted[0]:
                continue
            if identity(path) == wanted:
                matches.append(path)
        except FileNotFoundError:
            continue
    require(len(matches) == 1, "need exactly one local USB device matching the SSH board")
    return matches[0]


def sample():
    # Only run the regular collector as the unprivileged desktop user.
    agent = Path(__file__).resolve().parents[1] / "agents/host/xkvm-host-agent.py"
    state = runpy.run_path(str(agent))
    return state["collect_metrics"]()


def records(payload):
    for seq in range(COUNT):
        row = dict(payload, seq=seq, nonce=secrets.token_hex(8))
        line = json.dumps(row, separators=(",", ":"), allow_nan=False).encode()
        # Include a full packet and multi-packet lines. JSON permits trailing spaces.
        size = (0, 512, 1536, 1297)[seq % 4]
        yield line.ljust(max(0, size - 1)) + b"\n"


# Linux usbdevice_fs.h, asm-generic ioctl layout on x86_64 and arm64.
BULK = struct.Struct("@IIIP")
USBDEVFS_BULK = 0xC0005502 | (BULK.size << 16)
CLAIM, RELEASE = 0x8004550F, 0x80045510


def transfer(fd, ep, data=None):
    buf = ctypes.create_string_buffer(512 if data is None else data)
    length = len(buf) if data is None else len(data)
    arg = bytearray(BULK.pack(ep, length, 2500, ctypes.addressof(buf)))
    count = fcntl.ioctl(fd, USBDEVFS_BULK, arg, True)
    if data is None:
        return buf.raw[:count]
    require(count == length, "short host USB write")


def exchange(fd, eps, payload):
    for seq, line in enumerate(records(payload)):
        try:
            transfer(fd, eps["out"], line)
            require(transfer(fd, eps["in"]) == ack(line, seq), f"bad ACK at record {seq}")
        except OSError as error:
            raise RuntimeError(f"bulk record {seq} ({len(line)} B): {error}") from error
    transfer(fd, eps["out"], json.dumps({"done": COUNT}).encode() + b"\n")


def host():
    wanted, original, payload = json.load(sys.stdin)
    device = find_device(wanted)
    require(layout(device) == original + [INTERFACE], "original USB interfaces changed")
    interface = interfaces(device)[-1]
    number = struct.pack("@I", int(read(interface / "bInterfaceNumber"), 16))
    eps = {read(p / "direction"): int(read(p / "bEndpointAddress"), 16)
           for p in interface.glob("ep_*") if read(p / "type") == "Bulk"}
    require(set(eps) == {"in", "out"}, "missing bulk endpoint pair")
    bus, dev = [int(read(device / name)) for name in ("busnum", "devnum")]
    print(f"Host: {device.name}, {read(device/'speed')} Mbps, "
          f"OUT={eps['out']:#04x}, IN={eps['in']:#04x}", flush=True)
    with open(f"/dev/bus/usb/{bus:03}/{dev:03}", "r+b", buffering=0) as usb:
        fd = usb.fileno()
        # Never detach the HID or mass storage drivers.
        fcntl.ioctl(fd, CLAIM, number)
        try:
            exchange(fd, eps, payload)
        finally:
            fcntl.ioctl(fd, RELEASE, number)


def wait_layout(device, expected, timeout, remote=None):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if remote and remote.poll() is not None:
            return False
        try:
            if layout(device) == expected:
                if INTERFACE not in expected:
                    return True
                current = interfaces(device)
                if current and len(list(current[-1].glob("ep_*"))) == 2:
                    return True
        except FileNotFoundError:
            pass
        time.sleep(0.1)
    return False


def main(run):
    require(os.geteuid() != 0, "run as your normal desktop user, not sudo")
    source = Path(__file__).read_bytes()
    udc, wanted = json.loads(subprocess.check_output(
        SSH + ["xkvm", "python3 -I - --check-board"], input=source))
    device = find_device(wanted)
    original = layout(device)
    require([i[0] for i in original] == [3, 3, 3, 8], "expected three HID functions and mass storage")
    print(f"Matched xkvm ({udc}) to {device.name}: {read(device/'speed')} Mbps, "
          "3 HID + storage, no mounted image.", flush=True)
    if not run:
        print("Read-only check passed. Use --run to test a temporary USB interface.")
        return

    require(sys.stdin.isatty(), "run --run from an interactive terminal for sudo")
    payload = sample()
    # Validate serialization before changing the USB configuration.
    next(records(payload))
    print("USB will re-enumerate twice. Local sudo first; board sudo second.", flush=True)
    subprocess.run(["sudo", "-v"], check=True)
    temp = subprocess.check_output(SSH + ["xkvm",
        'set -e; f=$(mktemp /tmp/xkvm-probe.XXXXXXXX); cat > "$f"; echo "$f"'], input=source).decode().strip()
    require(re.fullmatch(r"/tmp/xkvm-probe\.[a-zA-Z0-9]{8}", temp), "unexpected temporary path")
    command = f"trap 'rm -f -- {temp}' EXIT; sudo /usr/bin/python3 -I {temp} --board"
    remote = subprocess.Popen(SSH + ["-tt", "xkvm", command])
    try:
        require(wait_layout(device, original + [INTERFACE], 120, remote), "probe did not enumerate")
        subprocess.run(["sudo", "-n", "/usr/bin/python3", "-I", str(Path(__file__).resolve()), "--host"],
                       input=json.dumps([wanted, original, payload]).encode(), check=True)
    finally:
        result = remote.wait()
        require(wait_layout(device, original, 10) and identity(device) == wanted,
                "could not verify original USB layout; check the board")
        print("Host: original USB interfaces restored.")
    require(result == 0, f"board exited with status {result}")
    print(f"PASS: {COUNT} JSON records acknowledged over USB, no TCP metrics connection used.")


if __name__ == "__main__":
    try:
        action = sys.argv[1:]
        if action == ["--check-board"]:
            print(json.dumps(check_board()))
        elif action == ["--board"]:
            board()
        elif action == ["--host"]:
            host()
        elif action in ([], ["--run"]):
            main(bool(action))
        else:
            sys.exit(__doc__)
    except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"USB probe failed: {error}")
