import { m } from "@localizations/messages.js";
import { playoutStatus, playoutValue, frequency, type SenderState } from "@/video/tuning";

const kib = (bytes?: number) => (bytes == null ? "—" : (bytes / 1024).toFixed(1) + " KiB");

export default function SenderStats({ pipeline: p, tuning, playout, clock }: SenderState) {
  const rows = [
    [m.pipeline_capture(), p?.queue],
    [m.pipeline_encode(), p?.encode],
    ["Native IPC", p?.ipc],
    [m.pipeline_send(), p?.send],
    [m.video_interval_in(), p?.inputInterval],
    [m.video_interval_out(), p?.outputInterval],
    [m.video_interval_rtp(), p?.sendInterval],
    [m.video_packets(), p?.packets],
    [m.video_bytes(), p?.bytes, 1024],
    [`IDR · ${p?.idr?.count ?? 0} (KiB)`, p?.idr, 1024],
    [`P · ${p?.inter?.count ?? 0} (KiB)`, p?.inter, 1024],
  ] as const;
  return (
    <>
      <h4 className="pt-2 text-xs font-semibold">
        {m.video_sender_window({ frames: p?.frames ?? 0 })}
      </h4>
      <div className="space-y-1 rounded-lg border border-slate-200 p-3 text-xs dark:border-slate-700">
        <div className="flex justify-between gap-2">
          <span>
            {tuning.video_rate_control.toUpperCase()} · {tuning.video_quality_factor} kbps · GOP{" "}
            {tuning.video_gop}
          </span>
          <span>RTP Pacing · {tuning.video_pacing_ms} ms</span>
        </div>
        <div className="flex flex-wrap justify-between gap-2 tabular-nums">
          <span>RKVENC · {frequency(clock?.currentHz)}</span>
          <span>
            {m.video_reencode()} · {p?.maxReencode ?? "—"}
          </span>
        </div>
        {clock?.failed && (
          <p className="text-amber-600 dark:text-amber-400">{m.video_clock_error()}</p>
        )}
        <div>
          Playout Delay · {playoutStatus(playout)}
          {playout.id && " · " + playoutValue(tuning.video_playout_max_ms)}
        </div>
        {p && (
          <>
            <div className="flex justify-between gap-2 pt-2 font-semibold">
              <span>{m.video_actual_rate()}</span>
              <span className="tabular-nums">
                {p.kbps == null ? "—" : Math.round(p.kbps) + " kbps"}
              </span>
            </div>
            <table className="w-full text-right tabular-nums">
              <thead className="text-slate-500 dark:text-slate-400">
                <tr>
                  <th className="py-1.5 text-left font-normal">{m.video_units()}</th>
                  <th>{m.video_mean()}</th>
                  <th>P95</th>
                  <th>Max</th>
                </tr>
              </thead>
              <tbody className="font-mono">
                {rows.map(([label, stat, scale = 1]) => (
                  <tr key={label} className="border-t border-slate-200 dark:border-slate-700">
                    <th className="py-1.5 text-left font-sans font-normal">{label}</th>
                    {(["mean", "p95", "max"] as const).map(k => (
                      <td key={k}>{stat ? (stat[k] / scale).toFixed(2) : "—"}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
            <div className="flex justify-between gap-2 border-t border-slate-200 pt-2 dark:border-slate-700">
              <span>{m.video_last_idr()}</span>
              <span>{kib(p.lastIdrBytes)}</span>
            </div>
            <div className="flex justify-between gap-2">
              <span>{m.video_peak()}</span>
              <span>{kib(p.peakBytes)}</span>
            </div>
            <p className="text-slate-500 dark:text-slate-400">{m.video_peak_help()}</p>
          </>
        )}
      </div>
    </>
  );
}
