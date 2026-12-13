#!/usr/bin/env bash
# Run on an idle Radxa ZERO 3. CSV to stdout; progress to stderr.
set -euo pipefail
cd "$(dirname "$0")"
codec=${1:-h265}
case "$codec" in h264|h265) ;; *) echo "Expected h264 or h265" >&2; exit 2;; esac
dev=/sys/class/devfreq/fdf40000.rkvenc
sessions=/proc/mpp_service/rkvenc/sessions-info
old=$(cat "$dev/min_freq")
high=400000000
[[ -x ./venc_bench && -w "$dev/min_freq" && -r "$sessions" ]]
[[ "$old" -le "$high" && "$(cat "$dev/max_freq")" -ge "$high" ]]
grep -qw "$high" "$dev/available_frequencies"
[[ "$(cat /sys/class/thermal/thermal_zone0/type)" == soc-thermal ]]

restore() {
    echo "$old" >"$dev/min_freq"
    [[ "$(cat "$dev/min_freq")" == "$old" ]]
    echo "Restored VENC minimum: $old Hz" >&2
}
trap restore EXIT
trap 'exit 130' INT TERM HUP
echo 'run,codec,max_reencode,scene,seq,submitted_us,encoded_us,bytes,freq_hz,soc_mC'
# Reverse the second pass so startup and temperature drift are balanced.
for run in A1 B1 C1 D1 D2 C2 B2 A2; do
    if grep -q RKVENC "$sessions"; then
        echo "VENC is busy. Disconnect the viewer first." >&2
        exit 1
    fi
    case "$run" in A*|C*) floor=$old;; *) floor=$high;; esac
    case "$run" in A*|B*) retries=1;; *) retries=0;; esac
    echo "$floor" >"$dev/min_freq"
    [[ "$(cat "$dev/min_freq")" == "$floor" ]]
    echo "$run: $codec min=$floor Hz max_reencode=$retries" >&2
    timeout -k 2s 18s env LD_LIBRARY_PATH=/usr/lib/xkvm ./venc_bench "$codec" "$retries" "$run" 3>&1 >/dev/null
done
