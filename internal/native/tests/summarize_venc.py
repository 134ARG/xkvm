"""Validate a bench_venc.sh capture and print per-condition CSV summaries."""
import csv
import math
import statistics
import sys
from collections import defaultdict


def summarize(source, dest):
    runs = defaultdict(list)
    for row in csv.DictReader(source):
        runs[row["run"]].append(row)
    if set(runs) != {group + n for group in "ABCD" for n in "12"}:
        raise ValueError("Expected both passes of A, B, C and D")
    codecs = {row["codec"] for rows in runs.values() for row in rows}
    if len(codecs) != 1:
        raise ValueError("Compare only one codec in each file")
    codec = codecs.pop()
    for run, rows in runs.items():
        if len(rows) != 360:
            raise ValueError(f"{run}: incomplete run")
        for i, row in enumerate(rows):
            if row["max_reencode"] != ("1" if run[0] in "AB" else "0"):
                raise ValueError(f"{run}: unexpected re-encode limit")
            if row["scene"] != ("static" if i < 120 else "motion"):
                raise ValueError(f"{run}: invalid scene sequence")
            if int(row["encoded_us"]) < int(row["submitted_us"]) or int(row["bytes"]) <= 0:
                raise ValueError(f"{run}: invalid output sample")
            if i and int(row["seq"]) != int(rows[i - 1]["seq"]) + 1:
                raise ValueError(f"{run}: nonconsecutive output")
    out = csv.writer(dest, lineterminator="\n")
    out.writerow(("codec group scene max_reencode MHz frames mean_ms p95_ms p99_ms "
                  "max_ms over_budget_frames fps kbps max_frame_KiB min_C max_C").split())
    for group in "ABCD":
        for scene in ("static", "motion", "all"):
            samples = []
            intervals = elapsed = 0
            for suffix in "12":
                rows = [r for r in runs[group + suffix] if scene == "all" or r["scene"] == scene]
                samples.extend(rows)
                intervals += len(rows) - 1
                elapsed += int(rows[-1]["encoded_us"]) - int(rows[0]["encoded_us"])
            rates = {int(r["freq_hz"]) for r in samples}
            if group in "BD" and rates != {400000000}:
                raise ValueError(f"{group}: 400 MHz floor not observed: {rates}")
            mhz = "/".join(str(rate // 1000000) for rate in sorted(rates))
            durations = sorted((int(s["encoded_us"]) - int(s["submitted_us"])) / 1000 for s in samples)
            n = len(durations)
            fps = intervals * 1e6 / elapsed
            kbps = sum(int(s["bytes"]) for s in samples) * 8 * fps / (1000 * n)
            temps = [int(s["soc_mC"]) / 1000 for s in samples]
            out.writerow([
                codec, group, scene, samples[0]["max_reencode"], mhz, n,
                round(statistics.mean(durations), 3), durations[math.ceil(n * .95) - 1],
                durations[math.ceil(n * .99) - 1], durations[-1],
                sum(t > 1000 / 60 for t in durations), round(fps, 2), round(kbps, 1),
                round(max(int(s["bytes"]) for s in samples) / 1024, 2), min(temps), max(temps)
            ])


if __name__ == "__main__":
    with open(sys.argv[1], encoding="utf8") as f:
        summarize(f, sys.stdout)
