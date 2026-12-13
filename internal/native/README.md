# xkvm-native

This component (`internal/native/`) acts as a bridge between Golang and native (C/C++) code.
It manages spawning and communicating with a native process via sockets (gRPC and Unix stream).

For performance-critical operations such as video frame, **a dedicated Unix socket should be used** to avoid the overhead of gRPC and ensure low-latency communication.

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

## Debugging

To enable debug mode, create a file called `.native-debug-mode` in the `/etc/xkvm` directory.

```bash
touch /etc/xkvm/.native-debug-mode
```

This will cause the native process to listen for SIGHUP signal and crash the process.

```bash
pgrep native | xargs kill -SIGHUP
```