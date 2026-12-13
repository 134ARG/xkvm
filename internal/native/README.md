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

## Debugging

To enable debug mode, create a file called `.native-debug-mode` in the `/etc/xkvm` directory.

```bash
touch /etc/xkvm/.native-debug-mode
```

This will cause the native process to listen for SIGHUP signal and crash the process.

```bash
pgrep native | xargs kill -SIGHUP
```