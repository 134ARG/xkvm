"""Decode synthetic H.265, checking each of 1080 rows at three x positions."""
import csv
import statistics
import subprocess
import sys
from pathlib import Path

import numpy as np

WIDTH, HEIGHT = 1920, 1080
LEVELS = (0, 20, 30, 35, 40, 45, 50, 55, 60, 65, 70, 75, 80, 90, 100)
PER = 60
STARTS = (0, 832, 1664)
BANDS = 0x8000 | ((np.arange(HEIGHT, dtype=np.uint16) // 16) << 8)


def word(i):
    return BANDS | (i & 15) | (((i & 15) ^ 15) << 4)


def decode_rows(y, i):
    # Vote on the middle eight luma samples of each bit, avoiding block edges.
    strips = np.stack([y[:, x:x+256] for x in STARTS])
    cells = strips.reshape(3, HEIGHT, 16, 16)[:, :, :, 4:12]
    bits = np.packbits(cells.sum(axis=3) > 8 * 125, axis=2, bitorder="little")
    words = bits.view("<u2").reshape(3, HEIGHT)
    old = words == word(i - 3)
    unknown = (words != word(i)) & ~old
    bad_y = np.flatnonzero(old.any(axis=0))
    return {
        "old_rows": len(bad_y),
        "first_old": int(bad_y[0]) if bad_y.size else -1,
        "unknown_rows": int(unknown.any(axis=0).sum()),
        "mixed_rows": int((old.any(axis=0) & ~old.all(axis=0)).sum()),
    }


def read_times(path):
    with path.with_suffix(".csv").open(newline="") as f:
        rows = [{k: int(v) for k, v in row.items()} for row in csv.DictReader(f)]
    if len(rows) != PER * (len(LEVELS) + 1):
        raise ValueError("incomplete benchmark")
    for i, r in enumerate(rows):
        level = 100 if i < PER else LEVELS[i // PER - 1]
        if (r["frame"] != i or r["lines"] != HEIGHT * level // 100 or r["bytes"] <= 0
                or r["seq"] != rows[0]["seq"] + i or not r["start_us"] <= r["sent_us"] <= r["ready_us"]
                or not r["lines"] <= r["at_send"] <= r["at_return"] <= HEIGHT
                or r["returned_us"] < r["sent_us"] or r["complete_us"] < r["start_us"] + 16000):
            raise ValueError(f"invalid sample {i}")
    if path.with_suffix(".h265").stat().st_size != sum(r["bytes"] for r in rows):
        raise ValueError("bitstream size does not match frame lengths")
    return rows


def analyze(path):
    rows = read_times(path)
    cmd = ["ffmpeg", "-nostdin", "-loglevel", "error", "-xerror", "-f", "hevc", "-i",
           str(path.with_suffix(".h265")), "-vf", "extractplanes=y", "-fps_mode", "passthrough",
           "-f", "rawvideo", "-pix_fmt", "gray", "-"]
    with subprocess.Popen(cmd, stdout=subprocess.PIPE) as proc:
        try:
            for i, r in enumerate(rows):
                y = proc.stdout.read(WIDTH * HEIGHT)
                if len(y) != WIDTH * HEIGHT:
                    raise ValueError(f"missing decoded frame {i}")
                r.update(decode_rows(np.frombuffer(y, np.uint8).reshape(HEIGHT, WIDTH), i))
            if proc.stdout.read(1) or proc.wait():
                raise ValueError("decoder failure or excess frames")
        finally:
            if proc.poll() is None:
                proc.kill()
    with path.with_suffix(".rows.csv").open("w", newline="") as f:
        out = csv.DictWriter(f, fieldnames=rows[0].keys())
        out.writeheader()
        out.writerows(rows)
    print(path.name, "clock samples:", sorted({r["hz"] for r in rows[PER:]}))
    print("  %    n  old  unk_only  first_old  late_p95  send_y  ret_y  call_ms  encode_ms  total_ms")
    for level in LEVELS:
        group = [r for r in rows[PER:] if r["lines"] == HEIGHT * level // 100]
        stale = [r["first_old"] for r in group if r["old_rows"]]
        unknown = sum(r["unknown_rows"] > 0 and not r["old_rows"] for r in group)
        first = statistics.median(stale) if stale else None
        late = sorted(r["late_us"] for r in group)[(95 * len(group) - 1) // 100]

        def duration(a, b):
            return statistics.median(r[b] - r[a] for r in group) / 1000

        send = statistics.median(r["at_send"] for r in group)
        ret = statistics.median(r["at_return"] for r in group)
        print(f"{level:3} {len(group):4} {len(stale):4} {unknown:9} "
              f"{str(first) if first is not None else '-':>10} {late:9} "
              f"{send:7.1f} {ret:6.1f} {duration('sent_us', 'returned_us'):8.3f} "
              f"{duration('sent_us', 'ready_us'):10.3f} "
              f"{duration('start_us','ready_us'):9.3f}")
    if any(r["old_rows"] or r["unknown_rows"] for r in rows if r["lines"] == HEIGHT):
        print("WARNING: full-frame control has marker mismatches; inspect before interpreting.")


if __name__ == "__main__":
    if len(sys.argv) == 1:
        sys.exit("usage: summarize_overlap.py /path/to/still /path/to/motion")
    for arg in sys.argv[1:]:
        analyze(Path(arg))
