# XKVM native video

The application launches the same binary with `-subcomponent=native`. The
helper owns the Rockchip SDK, V4L2 and encoder threads. Each launch gets two
fresh Unix stream socket pairs via `exec.Cmd.ExtraFiles`; no listening socket,
environment-based discovery or stdout handshake is involved.

- FD 3 carries JSON control messages. An `init` request starts the hardware.
  Its ready response includes any HDMI state already reported. Later snapshots
  include the streaming status; a slow observer only needs the latest one.
  There is one outstanding command at a time, so the next non-event reply
  belongs to it. Keyframe requests are one-way.
- FD 4 carries encoded frames with the existing 40-byte little-endian header
  defined in `internal/videostream/frame.go`. Frame bytes never go through JSON.
  A blocked write times out after 3 seconds. A partial frame cannot be skipped
  safely, so the helper exits rather than reusing that stream.

Initialization has a 10-second deadline; normal calls have 5 seconds and IDR
requests 150 ms. A timeout waiting for the control slot does not kill the
helper. A failed write or missing reply retires that child and its sockets.
Recovery checks EDID before writing and restores the active session's rate
control and negotiated codec before starting video. A minute of stable operation
resets the consecutive restart budget. Both initialization failures and runtime
exits count toward the same limit. At the limit the monitor waits for the
`restartVideo` RPC; the WebRTC session and controls stay up. HDMI signal
loss is not a helper failure. `XKVM_DISABLE_VIDEO=1` skips the helper entirely.

The capture thread owns V4L2 buffers and VENC. Format and control changes
join the previous capture thread before changing its parameters. The HDMI
detector waits for signal changes; missing, unlocked and unsupported signals
do not consume the retry budget. Unrecoverable capture, encoder or detector
errors terminate the helper with a journal message. The parent then uses
the same recovery path as for an SDK crash.

The optional debug marker enables local SIGHUP crash testing only; there
is no crash command on the wire.

## RK3566 video rate checks

From the repository root on Linux, test the HDMI timing and SDK rate-control structures without opening any devices:

```bash
cc -Wall -Wextra -Werror -Iinternal/native/cgo/sdk/vendor/rockit/mpi/sdk/include \
  internal/native/tests/venc_rate_test.c -o bin/venc_rate_test && bin/venc_rate_test
```

On a live stream, compare the SDK snapshot at the top of the video debug output
(`getVideoLogStatus`) with `/proc/mpp_service/rkvenc/sessions-info`. The nominal
input and output rates should match the HDMI source, while `fps_calc` measures
throughput. For example, 59.94 Hz uses a 60/1 encoder budget, not a 60 Hz RTP
clock: RTP still follows the actual capture timestamps. The QP range and
re-encode limit are read-only diagnostics. Compare payload rates under the same
content, GOP and codec, not just two short windows from different animations.

## Temporary VENC 2×2 benchmark (Radxa ZERO 3)

After configuring the normal ARM64 build, build the opt-in standalone target:

```bash
make build_native
cmake --build internal/native/cgo/build --target venc_bench
```

Copy `internal/native/cgo/build/venc_bench` and `internal/native/tests/bench_venc.sh`
into a private directory on the board. Disconnect video viewers and leave the
encoder idle. With XKVM libraries installed under `/usr/lib/xkvm`, run there:

```bash
sudo bash bench_venc.sh h265 > frames.csv
```

Use `h264` for an independent AVC run. The script needs access to the hardware
encoder and the VENC devfreq minimum. It leaves the governor and maximum
alone, restores the original minimum on exit (including INT/TERM/HUP), and
does not change the service or saved settings. If forcibly killed, check
`/sys/class/devfreq/fdf40000.rkvenc/min_freq` against its pre-test value.

A/C use the original minimum, B/D temporarily request 400 MHz. A/B allow one
re-encode; C/D allow none. Each condition runs twice in reversed order. Rockit
settings are read back; the limit is not a count of actual retries. The same
synthetic UYVY 1080p60 sequence runs at VBR 5000, GOP 30. Each pass excludes
60 warmup frames and measures 120 still and 240 moving frames. It does not
capture HDMI or save pictures. Frequency and SoC temperature are sampled
every 15 frames. Analyze the CSV on the development host:

```bash
python3 internal/native/tests/summarize_venc.py frames.csv > summary.csv
```

Durations include time from submission to encoded output, including queueing.
The count over one 60 Hz frame period is **not** a count of dropped frames.
These are short encoder-only measurements, not whole-system latency or a
sustained thermal test.

## RK3566 HDMI capture timing (Radxa ZERO 3)

To distinguish frame acquisition from userspace queueing, build the optional
`capture_bench` target in the same ARM64 build tree:

```bash
cmake --build internal/native/cgo/build --target capture_bench
```

Copy the binary to the board, disconnect all viewers and keep HDMI active.
From its directory, run:

```bash
sudo timeout -k 2s 35s env LD_LIBRARY_PATH=/usr/lib/xkvm ./capture_bench
```

The probe uses the native capture loop, H.265, VBR 5000 kbps, GOP 30 and no
re-encode. It doesn't request a VENC frequency, change saved settings, or
save/transmit pictures. Only this binary wraps the V4L2 calls and
`RK_MPI_VENC_SendFrame`; no instrumentation is linked into XKVM. Allow about
11 seconds at 60 Hz (60 warmup + 600 measured frames). The standalone run
excludes WebRTC, Go IPC and the session clock boost.

Results are in **microseconds**. The sidebar's capture-to-submit metric ends
at PTS assignment, so compare it with `timestamp -> DQBUF` plus `DQBUF -> PTS`.
`DQBUF -> SendFrame` includes the latter. The call duration includes any retry,
not the wait for encoded output. Slot timings compare the **same** V4L2 index
across uses, not the latency of the displayed frame. `missing_seq` counts gaps
in V4L2 sequence numbers, not network losses.

On a ZERO 3 at 1080p60 (kernel 6.1.84-12-rk2410-nocsf, RKISP 0x50 v02.06.01,
online mainpath UYVY), a reference run measured 16.189 ms from the driver
timestamp to dequeue, 0.010 ms from dequeue to PTS, and 0.071 ms inside
SendFrame. Three slots rotated every 50 ms with no sequence gaps.

In the matching RKISP 2.1 BSP sources under `drivers/media/platform/rockchip/isp`,
`rkisp.c` records `frm_timestamp` at frame start. For online input,
`dmarx.c:rkisp_dmarx_get_frame` returns this timestamp and
`capture_v21.c:mi_frame_end` copies it to the completed buffer. The
`/proc/rkisp-vir0` output delay uses the same origin, truncated to integer ms.
This is not evidence of an extra queued frame. The generic module parameters
`wait_line` and `wrap_line` do not establish support for synchronized partial
frames: v2.1 lacks the separate early-completion handling in `capture_v30.c`
and the mainpath wrap operation in `capture_v32.c`.

## RKISP 2.1 RAWAF status probe (Radxa ZERO 3)

This is a V4L2 **frame-end metadata** test, not an early-buffer mode. Use
exported headers from the board's BSP (including `linux/rk-isp21-config.h`).
With an existing ARM64 build tree, set `RKISP_UAPI` to the kernel's
`usr/include` directory and build only the probe:

```bash
cmake -S internal/native/cgo -B internal/native/cgo/build -DRKISP_UAPI="$RKISP_UAPI"
cmake --build internal/native/cgo/build --target isp_probe
```

Copy `isp_probe` to the board. Leave HDMI at 1080p60 with the mainpath
configured for UYVY. Disconnect viewers and wait for the Output line in
`/proc/rkisp-vir0` to disappear. Run `sudo timeout -k 2s 20s ./isp_probe`.
The test owns video0 (mainpath), video8 (stats) and video9 (params) for
about six seconds. It maps only metadata, never images. It requires zero
`wait_line` and `wrap_line`, does not change them, and does not start VENC.

Each phase skips 12 frames then measures 60. The probe checks the driver's
RAWAF switch, matches the parameter ID and frame number, and counts frame
sequence discontinuities. On 6.1.84-12-rk2410-nocsf, ISP 0x50 v02.06.01:

| RAWAF | Requested threshold (AF window) | Applied | RAWAF stats | ISP IRQ delta | SOF → stats (ms) |
|---|---|---:|---:|---:|---:|
| Off | — | 60 | 0 | 120 | 16.024 |
| On | None | 60 | 0 | 120 | 16.114 |
| On | 8/15 | 60 | 0 | 119 | 16.040 |
| On | 12/15 | 60 | 0 | 120 | 16.037 |
| Off | — | 60 | 0 | 119 | 16.027 |

`rawaf_stats=0` means no valid AF measurement, so `line0` and
`int_state_or` are **unavailable**, not evidence that no hardware event
fired. IRQ deltas include frame start/end and are sampled asynchronously.
In this BSP, `isp_stats_v21.c` samples the raw 3A status on frame end.
`isp_params_v21.c` programs the measurement window and threshold, but the
separate RAWAF interrupt unmask in `rkisp.c` is tied to early buffer
completion. The probe deliberately leaves that path alone. These results
cannot establish a safe DMA handoff point or rule out hardware support.

## RK3566 CSI and mainpath progress (Radxa ZERO 3)

Build `cmake --build internal/native/cgo/build --target csi_probe` in the
configured ARM64 tree. Copy the executable to the board. Disconnect viewers,
keep HDMI active and leave video0 configured for single-plane UYVY 1080p60.
The probe owns an isolated stream for about four seconds. It requires access
to video0 and read-only MMIO via `/dev/mem`. It checks the ISP version, device
tree range, page size, format and power state, then reads fixed offsets on
the first two RKISP pages only while streaming. No register writes, image
mapping, early buffer delivery or VENC. If access is denied, stop the test.

```bash
sudo timeout -k 2s 12s ./csi_probe > compare.csv 2> compare.log
# On the development host, after copying back compare.csv:
python3 internal/native/tests/summarize_csi.py compare.csv
```

The CSV uses monotonic microseconds. 180 frame timestamps bound 179 sample
intervals. Each row records a read bracket, not a hardware interrupt time.
`switches` counts changes to the shadow mainpath buffer selection without
logging addresses. Regressing elapsed time against lines 40–1040 excludes
edge resets. A threshold time is the midpoint of the first sample at or
above the threshold; lead to DQBUF is measured from that sample's end.

On 6.1.84-12-rk2410-nocsf with the TC35874X, the CSI line and MI byte/pixel
counters read zero. The common ISP stop path in `rkisp.c` uses offset 0x64c
bits 13:0 as an output line (`ISP3X_ISP_DEBUG2` in `regs_v3x.h`), although
`regs_v2x.h` labels the same offset `ISP_CT_OFFSET_G`. In 14,610 samples this
field ramped to as high as 1079 at a median 14.815 µs/line. All 179 observed
decreases coincided with slot changes within sampling resolution. This
supports **frame progress** on this board, not a portable register contract
or confirmation that DMA has committed a particular row. The observed
4.141 ms median from the 810-line sample to dequeue is not measured savings.

## RK5-B: synthetic producer versus hardware encoder

This isolated benchmark intentionally races the RK3566 encoder against
**synthetic** writes to initialized, uncached MMZ buffers. It never opens a
camera, reads a real display, or changes the streaming service. Do not
apply this access pattern to a queued V4L2 buffer: [VIDIOC_QBUF](https://docs.kernel.org/userspace-api/media/v4l/vidioc-qbuf.html)
does not grant the application ownership while capture is in progress.

Build `cmake --build internal/native/cgo/build --target overlap_bench`.
Copy the binary and `internal/native/tests/bench_overlap.sh` to a fresh private
directory on the board. With viewers disconnected, run there:

```bash
sudo bash bench_overlap.sh
```

The script temporarily requests a 400 MHz VENC floor, restores the old floor
on exit, and refuses to overwrite result files. Allow about 35 seconds.
Copy `still.csv`, `motion.csv`, `still.h265`, and `motion.h265` back to one
directory. On the host with NumPy and an HEVC-capable FFmpeg:

```bash
python3 internal/native/tests/summarize_overlap.py /path/to/still /path/to/motion
```

Each scene has 60 warmup frames then 60 per threshold. The producer targets
16 ms per 1080-line UYVY frame, in steps of up to four rows. A separate
thread calls SendFrame; otherwise Rockit's pacing can stall the simulated
producer and give misleading clean results. `send_y` and `ret_y` are median
completed CPU rows at call entry and return, **not** the VENC read pointer.
`late_p95` is the P95 of worst producer deadline misses per frame, in µs.
`total_ms` is median simulated write start to encoded output, not display time.

The decoder checks a frame nibble, complement, band index and reference bit
in three strips per row. `old` counts frames with any marker from the same
slot's previous use (n−3). `unk_only` counts other frames with invalid
markers, not necessarily stale data. The per-frame `.rows.csv` files retain
both kinds of mismatch. Passing these spots is not a full pixel comparison.

On the ZERO 3 at 400 MHz, H.265 VBR 5000/GOP 30, no re-encode, the two
scenes combined gave 120/120 frames with stale markers at 40%; 74 stale
and 13 additional uncertain at 45%; no observed marker failures at 50%
or higher. Median total was 18.18 ms at 50% vs 26.13 ms at 100%.
This brackets the transition for these test patterns only. It does not
establish how far actual ISP writes trail the observed line counter or
provide a safe threshold for an unsynchronized handoff.

## RK5-C: can the real HDMI input hand off 648 rows early?

This is a capture timing test, **not** a change to XKVM's encoder. Keep
the ZERO 3 at 1080p60 with UYVY on video0. Build the standalone binary:

```bash
cmake --build internal/native/cgo/build --target crop_probe
```

Copy it to the board. Disconnect viewers, wait for the Output line to
disappear from `/proc/rkisp-vir0`, and run:

```bash
sudo timeout -k 5s 25s ./crop_probe > pairs.csv 2> run.log
tail -10 run.log
```

The mainpath remains full frame. The probe temporarily configures video1
(selfpath) for full frame, top 648 lines, then bottom 432 lines with no
rescaling. It checks the active format and crop, and restores the original
selfpath format and selection on exit. Check for `SP restore=verified` in
the log. It does not write MMIO, change clocks or modify the kernel.

For each phase, skip 20 matched pairs and measure the next 120. Both
sequence and monotonic frame timestamp must match. Only after both buffers
are dequeued does the probe compare a moving 32-byte sample on each row,
then requeue them. The CSV contains no pixels. A static screen can show
timing but cannot reliably expose stale content; use motion to test that.
After copying the CSV back, run:

```bash
python3 internal/native/tests/summarize_crop.py pairs.csv
```

Positive lead means the selfpath buffer was returned first. The expected
window for an early top crop is about 6.4 ms, not a few microseconds of
poll or ioctl ordering. Both controls should finish near frame end. Do
not infer availability of any part of the still-queued mainpath buffer
from a completed selfpath crop.

On the ZERO 3 the top was available a median 6.522 ms before the same
frame's full mainpath output. All 120 top pairs had at least 6 ms lead.
Neither full nor bottom-only selfpath output had a comparable lead. The
sampled bytes matched in all three phases.

### Real HDMI → two independent H.265 encoders

Build `cmake --build internal/native/cgo/build --target split_bench`.
Copy the executable and `internal/native/tests/bench_split.sh` to a fresh
private directory on the idle board. The same 1080p60 input is required.

```bash
sudo bash bench_split.sh 2>&1 | tee run.log
# Copy full1.csv, split1.csv, split2.csv, full2.csv to the development host:
python3 internal/native/tests/summarize_split.py /path/to/results
```

The script requests a 400 MHz VENC floor, runs full/split/split/full, then
restores the previous floor. Check the MP/SP restore messages for each
split and the final frequency in the log. Each worker waits for a normal
DQBUF, submits that completed DMA buffer, checks the returned PTS, releases
the encoded result and only then requeues the input. It does not export
image data or encoded payloads. Full uses 5000 kbps VBR; split uses 3000
for the top 648 rows on SP and 2000 for the bottom 432 on MP. Both use
GOP 30 and no re-encode. These are **two bitstreams**, not two fragments
of a single H.265 frame.

Discard the first 45 frames per lane. Pair the next 240 by sequence **and**
SOF; use the later output timestamp for each pair before taking percentiles.
On the test board, each split run yielded 238 common frames; the two-frame
startup offset excluded only the edges. All four runs sustained 60 fps.

| SOF to encoded picture (ms) | Samples | Mean | Median | P95 |
|---|---:|---:|---:|---:|
| Full | 480 | 26.415 | 25.705 | 29.278 |
| Both regions ready | 476 | 21.126 | 20.546 | 23.351 |

These are short, separate runs on live input, not a matched content replay.
The 5.159 ms median difference is a device-side result only. This benchmark
does not measure visual quality, decode, synchronization or presentation.

## Debugging

To enable debug mode, create a file called `.native-debug-mode` in the `/etc/xkvm` directory.

```bash
touch /etc/xkvm/.native-debug-mode
```

This will cause the native process to listen for SIGHUP signal and crash the process.

```bash
pgrep native | xargs kill -SIGHUP
```
