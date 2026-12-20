# XKVM Host Agent

Run this on the controlled Linux computer. The same CPU, memory, GPU, temperature,
network, uptime and failed-unit metrics feed the WebUI, VFD and VU meters.

## Choose the receiver on the XKVM device

In **Settings → Hardware → Host metrics**, enable the receiver, select a transport
and restart XKVM. Restarting re-enumerates USB; eject virtual media first.

- **Prefer USB (TCP fallback)** adds a vendor-specific bulk interface to the
  existing KVM cable. TCP remains available on the configured port (default
  9101). If the USB interface cannot be added, XKVM tries the standard gadget
  without it so keyboard, mouse and virtual media still work.
- **TCP only** does not add the USB interface. Use this for a network-only
  setup. Existing device configurations without a transport keep this mode.

New configurations default to USB preferred when metrics are enabled. The
host section of the environment monitor shows the **active** transport.

## Run manually

The agent needs Python 3 and psutil. USB requires read/write access to the
corresponding Linux usbfs device node. The packaged service runs as root.

```bash
# USB without a network fallback
python3 agents/host/xkvm-host-agent.py

# USB first; fall back to this address
python3 agents/host/xkvm-host-agent.py --xkvm-addr <xkvm-ip> --xkvm-port 9101
```

The agent locates the named XKVM Host Metrics interface, not a fixed USB bus,
device or endpoint number. If more than one XKVM is attached, select one with
`--usb-serial` or `XKVM_USB_SERIAL`. The agent does not claim HID or storage.

Both links carry one JSON object per line. USB adds a sequence number and
expects a matching JSON acknowledgement. If detection, claiming, transfer or
acknowledgement fails, the same sample goes to the configured TCP address.
The agent checks for USB every five seconds while using TCP and switches back
only after a valid acknowledgement. If neither works it retries with backoff
(1–10 seconds). No address means the agent never opens a TCP connection.

## RPM

```bash
make build_host_agent_rpm
```

The RPM installs `/usr/bin/xkvm-host-agent`, `/etc/xkvm-host-agent/agent.conf`
and `/usr/lib/systemd/system/xkvm-host-agent.service`. Existing configuration
files are preserved on upgrade. Set `XKVM_ADDR` for TCP fallback, or leave it
empty for USB only. `UPDATE_INTERVAL` defaults to 0.25 seconds.

```bash
sudo systemctl enable --now xkvm-host-agent
sudo journalctl -u xkvm-host-agent -f
```

Restart the agent after editing its configuration. Changing the USB device
number by unplugging or re-enumerating the KVM requires no agent restart.
