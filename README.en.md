# XKVM

[English](README.en.md) | [简体中文](README.md)

XKVM is a high-performance, open-source, 100% local KVM-over-IP solution running on a full Linux system. It provides remote keyboard/mouse input and 1080p 60fps hardware-encoded video streaming for remote machine management.

This thing is currently only adapted to the KVM platform I built myself: Radxa Zero 3 (rk3566) + tc358743 HDMI-CSI capture card. My capture card hardware is opensourced on OSHWHub [here](https://oshwhub.com/gth38/hdmi-csi). It should be fairly easy to port to other RK platforms.

## Overview

XKVM is based on JetKVM. I removed a bunch of stuff I do not need, such as cloud connection, network configuration, device management, and so on. After all, this runs on a full Linux system instead of buildroot. I added 2M-20M bitrate control, H.265 encoding, and customizable GPIO-based ATX power control/monitoring. I also added Linux, Windows, and macOS native frontend apps based on Tauri, mainly to work around the annoying browser WebRTC security restrictions when connecting through VPNs like Tailscale.

This project is mainly for personal use. I may drop it at any time.

## Release

XKVM releases are currently split into three packages:

| Package | Install on | Role |
|---|---|---|
| `xkvm_<version>_arm64.deb` | The XKVM device | Main XKVM service package. It runs the KVM server, WebUI, video capture/encoding, USB HID control, virtual media, GPIO power control, and other device-side features. |
| `xkvm-host-agent-<version>-*.rpm` | The controlled host, when using host metrics monitoring or VFD display metrics | Optional host-side metric sender. It reports CPU, memory, GPU, temperature, network, uptime, and failed systemd unit status to the XKVM host metrics listener. |
| `XKVM-Connector_<version>_aarch64.dmg` | Apple Silicon macOS clients | Optional native macOS frontend. Use it when you prefer a desktop app or need to avoid browser WebRTC restrictions across VPN/cross-LAN connections. |

Most users only need the Debian package on the XKVM device. The host agent and macOS connector are optional companion packages for their specific use cases.

In Settings → General, the device downloads the latest ARM64 Debian package. There is no total download deadline. A 60-second stall, interrupted transfer or transient HTTP error triggers a retry (up to three attempts total). Restarting a canceled download also resumes the same asset when the server supports ranges. Before installation, XKVM verifies the release size, SHA-256, package name, version, architecture and archive integrity. If verification metadata is missing, the UI offers a manual download instead.

## File Paths

XKVM follows standard Linux FHS conventions. Paths can be overridden via environment variables.

| Path | Env Override | Purpose |
|---|---|---|
| `/etc/xkvm/` | `XKVM_CONFIG_DIR` | Configuration files |
| `/var/lib/xkvm/` | `XKVM_DATA_DIR` | Data files |

Main files:

| File | Description |
|---|---|
| `/etc/xkvm/kvm_config.json` | Main config (USB, video, auth, macros, etc.) |
| `/etc/xkvm/tls/` | TLS certificates |
| `/etc/xkvm/.native-debug-mode` | Create this file to enable native debug mode |
| `/var/lib/xkvm/images/` | Virtual media images (ISO/disk) |

When running through systemd, these directories are automatically created by `ConfigurationDirectory` and `StateDirectory`.

## `/etc/xkvm/kvm_config.json`

**This release uses grouped settings. Old files are not migrated automatically.** Back up the current file before upgrading and adapt the [passwordless example](kvm_config.example.json). It explicitly selects `auth.mode: "noPassword"`. Fresh installs, resets and files without a configured auth mode still open first-run setup. Check access settings, GPIO lines and polarity, PWM routes, USB identity and functions, VFD path and keyboard macros before restarting. Update standalone Tauri clients alongside the backend.

The Debian package includes the example under `/usr/share/doc/xkvm/kvm_config.example.json`; it never overwrites the active file. Before first startup, carry over any custom event retention limits into `host_event_log.max_days` and `host_event_log.max_mib` to avoid pruning older records with the default limits.

Dots below denote nesting: `video.bitrate_kbps` is a field of the `video` object. Missing fields use built-in defaults. Unknown keys are ignored and dropped on the next save. Omit `usb.identity.serial_number` to use the device ID.

| Key | Description | Values |
|---|---|---|
| `web.public_ipv4_endpoint`<br>`web.public_ipv6_endpoint` | Public IP lookup endpoints | URL/domain returning plain IP text;<br>`""` disables that family |
| `auth.mode` | Local authentication mode | `""`, `"password"`, `"noPassword"` |
| `auth.hashed_password`<br>`auth.token` | Local auth credentials | strings managed by local auth |
| `web.loopback_only` | Bind local access to loopback only | boolean |
| `web.tls_mode` | HTTPS certificate mode | `""`, `"self-signed"`, `"custom"` |
| `default_log_level` | Default logger level | `DISABLE`, `NOLEVEL`, `PANIC`, `FATAL`,<br>`ERROR`, `WARN`, `INFO`, `DEBUG`, `TRACE` |
| `video.bitrate_kbps` | Video bitrate | 1000–20000 kbps, default 5000. VBR cap (target is half) or CBR target |
| `video.rate_control` | Rate control | `vbr` (default) or `cbr` |
| `video.gop` | Periodic keyframe interval | 30 (default), 60, 120 or 300 frames. PLI/FIR can trigger an earlier IDR |
| `video.performance_mode` | Encoder performance mode | Default `true`. Requests the highest permitted RKVENC frequency during an active session with input signal |
| `video.max_reencode` | Maximum re-encode attempts | 0 (default, disabled) to 3. Set 1 to restore the original retry limit |
| `video.pacing_ms` | Intra-frame RTP scheduling window | 0 (default, immediate), 2, 4 or 8 ms |
| `video.playout_max_ms` | RTP playout delay hint | 0 ms (default), 10, 20, 50 ms or `null` (Auto, no hint). Unnegotiated sessions fall back to Auto. Saved preferences are preserved |
| `video.codec` | Video encoder | `-1` = Auto (client SDP order), `0` = H.264, `1` = H.265 |
| `native_max_restart_attempts` | Consecutive Native restart limit | `0` uses 5; resets after 60 seconds of stable operation |
| `keyboard.layout` | Keyboard mapping | `cs-CZ`, `da-DK`, `de-CH`, `de-DE`, `en-UK`,<br>`en-US`, `es-ES`, `nl-BE`, `fr-CH`, `fr-FR`,<br>`it-IT`, `ja-JP`, `nb-NO`, `sv-SE` |
| `keyboard.macros` | Saved keyboard macros | array of `{id,name,sort_order,steps}`;<br>max 25 macros, 10 steps, 10 keys per step |
| `video.edid` | Saved HDMI EDID | EDID hex/base64 string as stored by the UI |
| `jiggler.enabled` | Mouse jiggler enable | boolean |
| `jiggler` | Mouse jiggler schedule/limits | `{enabled,inactivity_limit_seconds,jitter_percentage,`<br>`schedule_cron_tab,timezone}`;<br>timezone is IANA/`UTC` |
| `usb.identity` | USB gadget identity | `{vendor_id,product_id,serial_number,`<br>`manufacturer,product}`;<br>IDs are hex strings like `0x1d6b` |
| `usb.devices` | USB gadget function switches | `{absolute_mouse,relative_mouse,`<br>`keyboard,mass_storage}` booleans |
| `gpio.power`<br>`gpio.reset`<br>`gpio.power_led`<br>`gpio.hdd_led` | GPIO ATX/LED mappings | `chip` string, `line` integer (`-1` disables),<br>`active_high` boolean |
| `sensors.env_chip`<br>`sensors.soc_chip` | hwmon chip selectors | hwmon chip names |
| `sensors.temp_feature`<br>`sensors.hum_feature`<br>`sensors.soc_feature` | hwmon feature selectors | hwmon feature names |
| `host_event_log` | Host event log, applied on save | `enabled` defaults to true; `max_days` 1–3650 (default 30), `max_mib` 1–256 (default 32). |
| `host_metrics.transport` | [Host metrics transport](agents/host/README.md) (Settings → Hardware; restart XKVM to apply) | `usb`: prefer USB with TCP fallback; `tcp`: TCP only. Defaults to `usb`. Set `tcp` explicitly for TCP only. |
| `host_metrics.enabled`<br>`host_metrics.listen_port`<br>`vfd.enabled`<br>`vfd.device_path`<br>`vfd.theme`<br>`vfd.brightness` | Host metrics receiver and VFD display support | Enabling VFD or VU also runs the receiver. Brightness 1–240 (default 63);<br>theme: `numeric`, `smart_trends`, `smart_numeric`, `dense`, `triple_bar`, `cpu`, `mika` |
| `vu` | PWM VU meters | `{enabled,dj_mode,meters:[{chip,channel,mode,source},…]}`;<br>`mode`: `scale_100` or `full_range`; `channel: -1` disables that output;<br>`source`: `cpu`, `ram`, `gpu`, `cpu_temp`, `gpu_temp`, `net_tx` or `net_rx` |
| `serial.port_path` | Serial console device | serial device path; `""` disables serial console |

VU meters have independent data source, PWM chip, channel, and mode selectors in Hardware settings. Changes apply immediately. Sources include CPU/memory/GPU usage, CPU/GPU temperatures, and network TX/RX. Usage maps linearly from 0–100%, temperatures from 0–100°C. Network rates use a fixed 1 Gbps (125 MB/s) maximum with the same logarithmic mapping as VFD trends. Both meters may select the same source but must use distinct PWM outputs.

`vu.meters` contains exactly two entries in physical meter order. Specify `source` and `mode` for both. CPU and RAM are only the default sources. The fixed calibration uses 1 kHz, normal polarity: `scale_100` reaches 0 dB at 43% PWM; `full_range` reaches +6 dB at 97% PWM. Missing or stale host metrics (over 3 seconds) smoothly return the needles to zero; reset network counters establish a new rate baseline.

DJ mode swings both needles 180 degrees out of phase over a two-second cycle, using 8–84% PWM duty with a half-second transition in and out. It runs independently of host telemetry and returns to the latest live readings when disabled.

The VFD theme selector applies immediately to a running renderer; the default remains `numeric`. `smart_trends` is designed for vertical mounting: four label/graph pairs automatically select CPU, RAM, GPU, CPU/GPU temperatures, and TX/RX. CP/RM/GP indicate utilization, TC/TG temperatures. Both temperature graphs use a 0–100°C scale, quantized to 0–5 pixels high. Each graph keeps seven one-second peak buckets, oldest on the left. Histories continue recording while hidden or another theme is selected.

Smart selection uses one-second score smoothing and evaluation, a 15-point switching margin, one-second candidate confirmation, and at least five seconds on screen. Only the replaced pair moves; idle selection returns to CPU/GPU/TX/RX. Network selection uses a fixed 1 Gbps (125 MB/s) link, with logarithmic graph levels. RAM scores zero below 30% usage; at or above 30%, its score is normalized from usage with 95% scoring 100. CPU/GPU temperature attention rises across 50–95°C / 60–105°C. These are display-selection ranges, not alarms. VFD enablement, device path, and listener port changes still require a service restart.

`smart_numeric` shares the smart trend selection and labels, replacing each graph with its current actual value. Switching between the two themes preserves selection and history. Utilization and temperatures are rounded to integers; network rates use decimal MB/s, with `.0`–`.9` below 0.95 MB/s. Each cell uses the existing two-digit 3×5 font; values that round to three digits display `HI`.

The original numeric theme and smart numeric share vertical digit rolls. Only changed digits roll, directly to their targets. Smart numeric uses a synchronized horizontal scan of the label and value when a metric changes, lasting about 0.19 seconds. Initial display, theme entry and reconnection show the current values immediately.

## Processes and logs

The network page reads `wlan0` on demand. NetworkManager (`nmcli`) supplies gateway, DNS and lease details. The OS manages networking and Avahi publishes the `.local` hostname.

systemd manages the XKVM application directly. The application manages the Native video and VFD helpers separately. Follow logs with `journalctl -u xkvm -f`. Diagnostic downloads include up to 300 recent service log entries (32 KiB).

Video startup failures and runtime exits share the `native_max_restart_attempts` limit. After retries run out, restart video from the video pane without reconnecting WebRTC. Keyboard, mouse, ATX, serial and settings remain available. Loss of HDMI signal does not restart the helper. If you set `XKVM_DISABLE_VIDEO=1`, unset it and restart the service to enable video.

## WebRTC sessions

Only one client receives video and controls the keyboard and mouse at a time. A new client takes over once its RPC channel opens. Failed negotiations and signaling reconnects leave a working session in place. When the active client disconnects without a replacement, video capture and encoding stop, but HDMI signal monitoring continues.

The web terminal and serial console open on demand. Select **Serial Console** on the toolbar to choose a port, configure it and open the console. Closing the panel (including with Esc) ends the shell or releases the serial port.

## USB and virtual media

**Virtual Media** lists local images and accepts uploads from the browser or desktop client. Images appear on the host as removable read-only disks. Eject the medium before changing USB identity or functions, disabling USB emulation, or deleting the mounted file. Ejecting from the host also updates the UI.

The USB switch binds or unbinds only the XKVM gadget, not the DWC3 driver. Host sleep and cable disconnects are normal states. If the controller, function links or HID nodes fail verification, XKVM pauses input and retries with backoff (up to 30 seconds). Recovery will not force re-enumeration while an image is attached. Eject it first if needed. Recovery never overrides an intentional USB disable.

## Host event log

Click **Events** on the main toolbar to view the timeline in a popover without resizing the video. Click outside or press Esc to close it. Expand a row for the power LED, HDMI and USB state at that point. Filter by category or warnings, search loaded records, page back through history, or export the visible results as JSONL.

XKVM records ATX requests, power LED changes, HDMI signal and mode changes, USB state and reconfiguration, virtual media and service lifecycle events even without a WebRTC session or Host Agent. The log does not collect keyboard or mouse input or host telemetry. A power LED is not an OS state.

**Settings → Host event log** controls recording, maximum age and storage. Files live under `$XKVM_DATA_DIR/events/` (default `/var/lib/xkvm/events/`). Expired records and the oldest over-budget segments are pruned even while recording is off.

## Demo

Screenshots below are from the Tauri native desktop UI (macOS):

Video settings: 1M-20M bitrate control and Auto, H.264 or H.265. If the client does not offer the selected codec, XKVM uses the other available codec.

Apply codec, rate control, bitrate, GOP, performance mode, re-encode limit and RTP settings together. Codec changes reconnect the viewer. Rate control, bitrate, GOP or retry limit changes restart the encoder; switching performance mode alone does not.

On Radxa ZERO 3, performance mode raises only the minimum frequency of `fdf40000.rkvenc`. The governor and maximum are unchanged. Disabling the mode, losing the signal, closing the last session or stopping the service restores the original floor. Without a supported devfreq interface the video still works. Settings and Connection Stats show the measured frequency and the SDK retry limit, not the number of retries performed. Disabling retries can reduce latency spikes at the cost of larger individual frames.

Pacing spreads frames larger than four packets into batches. The RTP Playout Delay hint is only sent if negotiated on video, and receivers can ignore it. Switching between Auto and an explicit range reconnects to avoid WebKit presentation stalls when entering low-latency mode and to clear cached limits when leaving it. It is independent of the client-side low-latency buffer switch.

Connection Stats in both the WebUI and Tauri shows device means and P95 over up to 120 recent frames (capture timestamp to encoder submission, encoding, IPC and RTP send) and receiver interval averages for buffering and decoding. Missing values appear as —. Assembly, buffering, decoding and first-packet-to-decode measurements overlap and must not be summed.

- Device statistics include encoded payload bitrate, IDR and P frame sizes and sample counts, packets per frame, and encoder input/output and RTP completion intervals. RTP send time includes packetization, pacing and writing, not network propagation.
- The decaying peak tracks `max(previous peak × 0.9999, current frame bytes)` on the sender. It is not the receiver’s jitter buffer delay. Changing encoder settings resets the 120-frame window, while reconnecting also resets the peak. For a repeatable comparison, reconnect before each run, replay the same animation and idle period, and vary one setting at a time.
- The low-latency switch is client-local and off by default. It requests a 0 ms target, not a guaranteed delay. Turn it off to restore the WebView default. Compare actual buffering, freezes and dropped frames within one session.
- Video element statistics sample submitted frames and callback metadata once per second. Expected display time excludes the CAS canvas and physical display. With sharpening enabled, CAS draw rate, CPU submission time and optional asynchronous GPU samples are shown separately. Sampling stops when the panel closes.
- The Linux desktop client needs a WebRTC-capable WebKitGTK build. If `RTCPeerConnection` is missing, open the WebUI in a WebRTC-capable browser instead.

<img src="images/video-demo.png" />

Hardware settings: USB device types, GPIO ATX control, case sensors, host metrics, and VFD display configuration.

<img src="images/gpio-sensor-vfd-settings.png" />

Sensors and host metrics: the main UI can show device environment sensors, host load, temperature, network traffic, and runtime state.

<img src="images/sensors-demo.png" />

## Contributing

Forks are welcome.

## License

See [LICENSE](LICENSE) for details.
