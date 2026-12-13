#!/usr/bin/env bash
# Run only on an idle board. Files contain synthetic markers, never HDMI.
set -euo pipefail
cd "$(dirname "$0")"
dev=/sys/class/devfreq/fdf40000.rkvenc
sessions=/proc/mpp_service/rkvenc/sessions-info
old=$(cat "$dev/min_freq")
high=400000000
[[ -x ./overlap_bench && -w "$dev/min_freq" && -r "$sessions" && -r /proc/rkisp-vir0 ]]
[[ "$old" -le "$high" && "$(cat "$dev/max_freq")" -ge "$high" ]]
grep -qw "$high" "$dev/available_frequencies"
idle() {
    if grep -q RKVENC "$sessions" || grep -q '^Output' /proc/rkisp-vir0; then
        echo "Video busy. Disconnect viewers first." >&2
        exit 1
    fi
}
idle
restore() {
    echo "$old" >| "$dev/min_freq"
    [[ "$(cat "$dev/min_freq")" == "$old" ]]
    echo "Restored VENC minimum: $old Hz" >&2
}
trap restore EXIT
trap 'exit 130' INT TERM HUP
echo "$high" > "$dev/min_freq"
[[ "$(cat "$dev/min_freq")" == "$high" ]]
set -C
for scene in still motion; do
    idle
    timeout -k 2s 30s env LD_LIBRARY_PATH=/usr/lib/xkvm ./overlap_bench "$scene" \
        3>"$scene.csv" 4>"$scene.h265" >/dev/null
done
