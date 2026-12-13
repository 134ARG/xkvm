"""Check and compare same-frame mainpath and selfpath dequeue timestamps."""
import csv
import statistics
import sys
from itertools import groupby, pairwise

PHASES = ((0, 1080), (0, 648), (648, 432))


def load(source):
    rows = ({k: int(v) for k, v in r.items()} for r in csv.DictReader(source))
    phases = [(key, list(g)) for key, g in groupby(rows, key=lambda r: (r["top"], r["rows"]))]
    if [key for key, _ in phases] != list(PHASES):
        raise ValueError("expected full, top and bottom phases")
    for key, group in phases:
        if len(group) != 120:
            raise ValueError(f"{key}: incomplete phase")
        for r in group:
            if not (0 < r["sof_us"] <= min(r["mp_dq_us"], r["sp_dq_us"])):
                raise ValueError(f"{key}: bad timestamps")
            if not (0 <= r["mismatch_rows"] <= r["rows"]):
                raise ValueError(f"{key}: invalid comparison count")
        for a, b in pairwise(group):
            if a["sof_us"] >= b["sof_us"] or b["unpaired"] < a["unpaired"]:
                raise ValueError(f"{key}: unordered samples")
    return phases


def summarize(phases):
    print("crop          MP ms    SP ms  lead p05   median      p95   gaps  unpaired  diff frames   diff rows")
    for (top, h), group in phases:
        mp = [r["mp_dq_us"] - r["sof_us"] for r in group]
        sp = [r["sp_dq_us"] - r["sof_us"] for r in group]
        lead = sorted(a - b for a, b in zip(mp, sp))
        gaps = sum(b["seq"] != (a["seq"] + 1) % 2**32 for a, b in pairwise(group))
        diffs = [r["mismatch_rows"] for r in group]
        print(f"{top:4}+{h:4} {statistics.median(mp)/1000:8.3f} {statistics.median(sp)/1000:8.3f}"
              f" {lead[(len(lead)*5-1)//100]/1000:9.3f} {statistics.median(lead)/1000:8.3f}"
              f" {lead[(len(lead)*95-1)//100]/1000:8.3f} {gaps:6} {group[-1]['unpaired']:9}"
              f" {sum(d > 0 for d in diffs):12} {sum(diffs):11}")


if __name__ == "__main__":
    with open(sys.argv[1], newline="") as source:
        summarize(load(source))
