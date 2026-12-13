"""Pair the two real HDMI encodes by source timestamp AND sequence, not row index."""
import csv
import statistics
import sys
from collections import defaultdict
from pathlib import Path

WARMUP, N = 45, 240


def load(path, split):
    lanes = defaultdict(list)
    with path.open(newline="") as source:
        for row in csv.DictReader(source):
            r = {k: int(v) for k, v in row.items()}
            if not (0 < r["sof_us"] <= r["dq_us"] <= r["sent_us"] <= r["returned_us"]
                    <= r["encoded_us"] and r["bytes"] > 0 and r["frame_end"] == 1):
                raise ValueError(f"{path}: invalid timing or payload")
            lane = lanes[r["rows"]]
            if r["i"] != len(lane) or (lane and lane[-1]["sof_us"] >= r["sof_us"]):
                raise ValueError(f"{path}: samples not in order")
            lane.append(r)

    if set(lanes) != ({648, 432} if split else {1080}):
        raise ValueError(f"{path}: wrong output heights")
    if any(len(lane) != WARMUP + N for lane in lanes.values()):
        raise ValueError(f"{path}: incomplete run")
    return {h: {(r["sof_us"], r["seq"]): r for r in lane[WARMUP:]} for h, lane in lanes.items()}


def p95(values):
    return sorted(values)[(95 * len(values) - 1) // 100]


def summarize(path):
    split = path.stem.startswith("split")
    lanes = load(path, split)
    keys = sorted(set.intersection(*(set(lane) for lane in lanes.values())))
    if len(keys) < 2:
        raise ValueError(f"{path}: no usable same-frame pairs")
    gaps = sum(b[1] != (a[1] + 1) % 2**32 for a, b in zip(keys, keys[1:]))
    if gaps:
        raise ValueError(f"{path}: {gaps} discontinuities inside the matched window")
    span = keys[-1][0] - keys[0][0]
    fps = (len(keys) - 1) * 1e6 / span
    kbps = sum(lane[k]["bytes"] for k in keys[1:] for lane in lanes.values()) * 8000 / span
    print(f"{path.stem}: same-SOF frames={len(keys)}/{N} gaps={gaps} fps={fps:.2f} kbps={kbps:.0f}")

    def dist(label, values):
        print(f"  {label:<23} median={statistics.median(values)/1000:7.3f} "
              f"p95={p95(values)/1000:7.3f} max={max(values)/1000:7.3f} ms")

    for h in sorted(lanes, reverse=True):
        r = [lanes[h][k] for k in keys]
        dist(f"{h} SOF -> dequeue", [d["dq_us"] - d["sof_us"] for d in r])
        dist(f"{h} SendFrame", [d["returned_us"] - d["sent_us"] for d in r])
        dist(f"{h} SOF -> output", [d["encoded_us"] - d["sof_us"] for d in r])
    ready = [max(lane[k]["encoded_us"] for lane in lanes.values()) - k[0] for k in keys]
    dist("whole picture ready", ready)
    if split:
        dist("top before bottom DQ", [lanes[432][k]["dq_us"] - lanes[648][k]["encoded_us"] for k in keys])
        dist("output separation", [lanes[432][k]["encoded_us"] - lanes[648][k]["encoded_us"] for k in keys])
    return ready


if __name__ == "__main__":
    directory = Path(sys.argv[1])
    full, split = [], []
    for run in ("full1", "split1", "split2", "full2"):
        ready = summarize(directory / f"{run}.csv")
        (split if run.startswith("split") else full).extend(ready)
    print("Pooled device times, ms:     full     split    reduction")
    for name, fn in [("mean", statistics.mean), ("median", statistics.median), ("p95", p95)]:
        a, b = fn(full) / 1000, fn(split) / 1000
        print(f"{name:24s} {a:8.3f} {b:9.3f} {a-b:12.3f}")
