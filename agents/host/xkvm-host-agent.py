#!/usr/bin/env python3
import argparse
import ctypes
import errno
import fcntl
import glob
import json
import os
import socket
import struct
import subprocess
import time

from pathlib import Path

import psutil

BOOT_TIME = None
AMD_GPU_BUSY_PATH = None
AMD_GPU_TEMP_PATH = None
CPU_TEMP_PATH = None
LAST_SYSTEMD_CHECK = 0.0
CACHED_FAILED_UNITS = 0
CONNECT_TIMEOUT_SECONDS = 2.0
IGNORED_NET_PREFIXES = (
    "lo",
    "docker",
    "br-",
    "veth",
    "vnet",
    "vmnet",
    "virbr",
    "lxc",
    "lxdbr",
    "podman",
    "cni",
    "flannel",
    "kube",
    "tunl",
    "tailscale",
    "zt",
    "zerotier",
    "wg",
    "tun",
    "tap",
    "ppp",
    "ipsec",
)


def init_hardware_paths():
    global AMD_GPU_BUSY_PATH, AMD_GPU_TEMP_PATH, CPU_TEMP_PATH

    paths = glob.glob("/sys/class/drm/card*/device/gpu_busy_percent")
    if paths:
        AMD_GPU_BUSY_PATH = paths[0]
        print(f"gpu busy path: {AMD_GPU_BUSY_PATH}")

    for hwmon in glob.glob("/sys/class/drm/card*/device/hwmon/hwmon*"):
        for i in range(1, 10):
            label_path = f"{hwmon}/temp{i}_label"
            input_path = f"{hwmon}/temp{i}_input"
            try:
                with open(label_path) as f:
                    if f.read().strip() == "junction" and os.path.exists(input_path):
                        AMD_GPU_TEMP_PATH = input_path
                        print(f"gpu temp path: {AMD_GPU_TEMP_PATH}")
                        break
            except FileNotFoundError:
                pass
        if AMD_GPU_TEMP_PATH:
            break

    for hwmon in glob.glob("/sys/class/hwmon/hwmon*"):
        for i in range(1, 10):
            label_path = f"{hwmon}/temp{i}_label"
            input_path = f"{hwmon}/temp{i}_input"
            try:
                with open(label_path) as f:
                    if f.read().strip() == "Tctl" and os.path.exists(input_path):
                        CPU_TEMP_PATH = input_path
                        print(f"cpu temp path: {CPU_TEMP_PATH}")
                        break
            except FileNotFoundError:
                pass
        if CPU_TEMP_PATH:
            break


def read_int(path, scale=1):
    try:
        with open(path, "rb", buffering=0) as f:
            return int(f.read().strip()) / scale
    except Exception:
        return 0


def read_float(path):
    try:
        with open(path, "rb", buffering=0) as f:
            return float(f.read().strip())
    except Exception:
        return 0.0


def collect_failed_units(now):
    global LAST_SYSTEMD_CHECK, CACHED_FAILED_UNITS

    if now - LAST_SYSTEMD_CHECK <= 20.0:
        return CACHED_FAILED_UNITS

    try:
        result = subprocess.run(
            ["systemctl", "--no-legend", "--plain", "--state=failed", "list-units"],
            capture_output=True,
            text=True,
            timeout=2,
        )
        CACHED_FAILED_UNITS = sum(
            1 for line in result.stdout.splitlines() if line.strip()
        )
        LAST_SYSTEMD_CHECK = now
    except Exception:
        pass
    return CACHED_FAILED_UNITS


def collect_net_bytes():
    rx_bytes = 0
    tx_bytes = 0

    try:
        for iface, counters in psutil.net_io_counters(pernic=True).items():
            if iface.startswith(IGNORED_NET_PREFIXES):
                continue
            rx_bytes += counters.bytes_recv
            tx_bytes += counters.bytes_sent
        return rx_bytes, tx_bytes
    except Exception:
        counters = psutil.net_io_counters()
        return counters.bytes_recv, counters.bytes_sent


def collect_metrics():
    now = time.time()
    mem = psutil.virtual_memory()
    net_rx_bytes, net_tx_bytes = collect_net_bytes()

    gpu_util = read_float(AMD_GPU_BUSY_PATH) if AMD_GPU_BUSY_PATH else 0.0
    gpu_temp = int(read_int(AMD_GPU_TEMP_PATH, 1000)) if AMD_GPU_TEMP_PATH else 0
    cpu_temp = int(read_int(CPU_TEMP_PATH, 1000)) if CPU_TEMP_PATH else 0

    return {
        "ts": int(now),
        "metrics": {
            "cpu": {"util": round(psutil.cpu_percent(interval=None), 1)},
            "ram": {
                "util": round(mem.percent, 1),
                "total_mb": mem.total // (1024 * 1024),
                "used_mb": mem.used // (1024 * 1024),
            },
            "gpu": {"util": round(gpu_util, 1), "temp": gpu_temp},
            "temp": {"cpu": cpu_temp, "gpu": gpu_temp},
            "net": {"rx_bytes": net_rx_bytes, "tx_bytes": net_tx_bytes},
            "sys": {
                "uptime": int(now - BOOT_TIME) if BOOT_TIME else 0,
                "failed_units": collect_failed_units(now),
            },
        },
    }


USB_RECHECK_SECONDS = 5
USB_INTERFACE = "XKVM Host Metrics"
USB_DEVICES = Path("/sys/bus/usb/devices")

# Linux usbdevice_fs.h, native struct usbdevfs_bulktransfer. usbfs is also
# used by the standalone probe; no Python USB package or USB NIC is needed.
BULK = struct.Struct("@IIIP")
USBDEVFS_BULK = 0xC0005502 | (BULK.size << 16)
USBDEVFS_CLAIMINTERFACE = 0x8004550F


def find_usb(serial):
    matches = []
    for interface in USB_DEVICES.glob("*:*"):
        try:
            if (interface / "bInterfaceClass").read_text().strip() != "ff":
                continue
            if (interface / "interface").read_text().strip() != USB_INTERFACE:
                continue
            if int((interface / "bInterfaceSubClass").read_text(), 16) != 0x58:
                continue
            if int((interface / "bInterfaceProtocol").read_text(), 16) != 1:
                continue
            device = USB_DEVICES / interface.name.split(":")[0]
            if serial and (device / "serial").read_text().strip() != serial:
                continue
            matches.append((device, interface))
        except FileNotFoundError:
            continue  # Driver enumeration is in progress.
    if len(matches) > 1:
        raise OSError("multiple XKVM devices, set XKVM_USB_SERIAL")
    if not matches:
        return None
    return matches[0]


class USBLink:
    def __init__(self, device, interface):
        self.number = int((interface / "bInterfaceNumber").read_text(), 16)
        self.eps = {
            (ep / "direction").read_text().strip(): int((ep / "bEndpointAddress").read_text(), 16)
            for ep in interface.glob("ep_*") if (ep / "type").read_text().strip() == "Bulk"
        }
        if set(self.eps) != {"in", "out"}:
            raise OSError("missing USB metrics endpoints")
        bus = int((device / "busnum").read_text())
        num = int((device / "devnum").read_text())
        self.fd = os.open(f"/dev/bus/usb/{bus:03}/{num:03}", os.O_RDWR | os.O_CLOEXEC)
        try:
            # Claim only the vendor interface, never detach HID or storage.
            fcntl.ioctl(self.fd, USBDEVFS_CLAIMINTERFACE, struct.pack("@I", self.number))
            # The previous sender may have quit after writing but before
            # reading its receipt. Drain at most one outstanding IN request.
            try:
                self.transfer("in", timeout=50)
            except OSError as exc:
                if exc.errno != errno.ETIMEDOUT:
                    raise
        except BaseException:
            self.close()
            raise

    def transfer(self, direction, data=None, timeout=900):
        buf = ctypes.create_string_buffer(512 if data is None else data)
        length = len(buf) if data is None else len(data)
        arg = bytearray(BULK.pack(self.eps[direction], length, timeout, ctypes.addressof(buf)))
        count = fcntl.ioctl(self.fd, USBDEVFS_BULK, arg, True)
        if data is None:
            return buf.raw[:count]
        if count != length:
            raise OSError("short USB write")

    def send(self, payload):
        seq = time.monotonic_ns()
        self.transfer("out", encode_metrics(dict(payload, seq=seq)))
        if json.loads(self.transfer("in")) != {"ack": seq}:
            raise OSError("incorrect USB metrics acknowledgement")

    def close(self):
        os.close(self.fd)  # usbfs releases the interface on close.


def encode_metrics(payload):
    return (json.dumps(payload, separators=(",", ":"), allow_nan=False) + "\n").encode()


class MetricsSender:
    def __init__(self, addr, port, serial):
        self.addr = addr
        self.port = port
        self.serial = serial
        self.usb = None
        self.tcp = None
        self.recheck = 0

    def close(self):
        if self.usb:
            self.usb.close()
            self.usb = None
        if self.tcp:
            self.tcp.close()
            self.tcp = None

    def send(self, payload):
        # A present interface alone is not proof the receiver is running.
        # Keep the working TCP socket until the first USB ACK.
        if self.usb or time.monotonic() >= self.recheck:
            try:
                if not self.usb:
                    match = find_usb(self.serial)
                    if match:
                        self.usb = USBLink(*match)
                    else:
                        self.recheck = time.monotonic() + USB_RECHECK_SECONDS
                if self.usb:
                    self.usb.send(payload)
                    if self.tcp:
                        self.tcp.close()
                        self.tcp = None
                    return "USB"
            except (OSError, ValueError) as exc:
                print(f"USB metrics unavailable: {exc}", flush=True)
                if self.usb:
                    self.usb.close()
                    self.usb = None
                self.recheck = time.monotonic() + USB_RECHECK_SECONDS

        if not self.addr:
            raise OSError("no working USB link and no TCP fallback configured")
        if not self.tcp:
            self.tcp = socket.create_connection((self.addr, self.port), CONNECT_TIMEOUT_SECONDS)
            self.tcp.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.tcp.sendall(encode_metrics(payload))
        return "TCP"


def push_loop(xkvm_addr, xkvm_port, update_interval, serial=None):
    global BOOT_TIME
    BOOT_TIME = psutil.boot_time()
    psutil.cpu_percent(interval=None)
    init_hardware_paths()
    sender = MetricsSender(xkvm_addr, xkvm_port, serial)
    active = None
    retry = 1
    try:
        while True:
            try:
                transport = sender.send(collect_metrics())
            except (OSError, ValueError) as exc:
                sender.close()
                active = None
                print(f"metrics unavailable: {exc}; retrying in {retry}s", flush=True)
                time.sleep(retry)
                retry = min(10, retry * 2)
                sender.recheck = 0
                continue
            if transport != active:
                print(f"host metrics connected over {transport}", flush=True)
                active = transport
            retry = 1
            time.sleep(update_interval)
    finally:
        sender.close()


def main():
    parser = argparse.ArgumentParser(description="Host metric agent for XKVM (USB first)")
    parser.add_argument("--usb-serial", default=os.getenv("XKVM_USB_SERIAL"), help="select a USB serial number")
    parser.add_argument("--xkvm-addr", default=os.getenv("XKVM_ADDR"), help="optional TCP fallback hostname or IP")
    parser.add_argument("--xkvm-port", type=int, default=os.getenv("XKVM_PORT", "9101"))
    parser.add_argument("--update-interval", type=float, default=os.getenv("UPDATE_INTERVAL", "0.25"))
    args = parser.parse_args()
    if not 1 <= args.xkvm_port <= 65535 or not 0 < args.update_interval < float("inf"):
        parser.error("invalid port or update interval")
    push_loop(args.xkvm_addr, args.xkvm_port, args.update_interval, args.usb_serial)


if __name__ == "__main__":
    main()
