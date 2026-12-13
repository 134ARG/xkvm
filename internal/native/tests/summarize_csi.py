"""Summarize a 1080p60 csi_probe run. No third-party modules (Python 3.10+)."""
import csv
import sys
from itertools import pairwise
from statistics import correlation, linear_regression, median


def load_frames(source):
    frames = {}
    prev = None
    for row in csv.DictReader(source):
        r = {k: int(v) for k, v in row.items()}
        seq, sof = r["seq"], r["sof_us"]
        if not (0 < sof <= r["begin_us"] <= r["end_us"] and r["dq_us"] > sof):
            raise ValueError(f"Frame {seq}: invalid timing")
        if prev:
            if prev["end_us"] > r["begin_us"]:
                raise ValueError("Samples out of order")
            if seq == prev["seq"]:
                if sof != prev["sof_us"] or r["dq_us"] != prev["dq_us"]:
                    raise ValueError(f"Frame {seq}: conflicting timestamps")
            elif seq != (prev["seq"] + 1) % 2**32 or prev["end_us"] >= sof:
                raise ValueError(f"Frame {seq}: sequence gap or overlapping intervals")
        r["t"] = (r["begin_us"] + r["end_us"]) / 2 - sof
        frames.setdefault(seq, []).append(r)
        prev = r
    # The last dequeue supplies the end timestamp of interval 179.
    if len(frames) != 179:
        raise ValueError(f"Expected 179 SOF intervals, got {len(frames)}")
    return list(frames.values())


def summarize(frames):
    samples = [r for frame in frames for r in frame]
    print(f"{len(frames)} intervals, {len(samples)} samples")
    for key in ("csi", "vc0", "bytes", "pixels", "offset", "raw0", "raw2",
                "isp_frame", "flags", "debug1", "out_line", "fbc", "switches"):
        values = {r[key] for r in samples}
        print(f"{key:10s} {min(values)}..{max(values)}, {len(values)} distinct")

    falls = switches = both = 0
    for a, b in pairwise(samples):
        fall = a["out_line"] > b["out_line"]
        switch = a["switches"] != b["switches"]
        falls += fall
        switches += switch
        both += fall and switch
    print(f"line falls={falls}, slot changes={switches}, same sample gap={both}")
    slopes, correlations = [], []
    for frame in frames:
        # Exclude edge resets. The hardware can start the next ramp just
        # before the driver timestamps SOF, so stay away from both edges.
        ramp = [(r["out_line"], r["t"]) for r in frame if 40 <= r["out_line"] <= 1040]
        if len({v for v, _ in ramp}) < 3:
            continue
        x, y = zip(*ramp)
        slopes.append(linear_regression(x, y).slope)
        correlations.append(correlation(x, y))
    if slopes:
        print(f"fitted={len(slopes)}, median us/line={median(slopes):.4f}, "
              f"min correlation={min(correlations):.6f}")
    dq = [f[0]["dq_us"] - f[0]["sof_us"] for f in frames]
    print(f"median SOF to DQBUF: {median(dq)/1000:.3f} ms")
    print("first observation: line   frames    SOF to sample (ms)    sample end to DQBUF (ms)")
    for line in (270, 540, 720, 810, 900, 972):
        hits = [next((r for r in f if r["out_line"] >= line), None) for f in frames]
        hits = [r for r in hits if r]
        if hits:
            when = median(r["t"] for r in hits) / 1000
            lead = median(r["dq_us"] - r["end_us"] for r in hits) / 1000
            print(f"{line:23d}{len(hits):9d}{when:22.4f}{lead:30.4f}")


if __name__ == "__main__":
    with open(sys.argv[1], newline="") as source:
        summarize(load_frames(source))
