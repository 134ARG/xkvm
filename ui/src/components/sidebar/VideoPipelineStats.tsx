import { m } from "@localizations/messages.js";
import { type ReceiverStats } from "./videoStats";

const ms = (value?: number) => (value == null ? "—" : value.toFixed(1) + " ms");

export default function VideoPipelineStats({ receiver }: { receiver: ReceiverStats }) {
  const rows = [
    [
      m.video_codec_title(),
      [
        receiver.codec,
        receiver.width && receiver.height ? `${receiver.width}×${receiver.height}` : null,
      ]
        .filter(Boolean)
        .join(" ") || "—",
    ],
    [m.pipeline_decoder(), receiver.decoder || "—"],
    [m.pipeline_buffer(), ms(receiver.buffer)],
    [m.pipeline_target_min(), [ms(receiver.target), ms(receiver.minimum)].join(" / ")],
    [m.pipeline_decode(), ms(receiver.decode)],
    [m.pipeline_drops(), receiver.drops ?? "—"],
    [
      m.pipeline_freezes(),
      [
        receiver.freezes ?? "—",
        receiver.freezeSeconds == null ? "—" : receiver.freezeSeconds.toFixed(2) + " s",
      ].join(" / "),
    ],
    [
      "PLI / FIR / NACK",
      [receiver.pli, receiver.fir, receiver.nack].map(x => x ?? "—").join(" / "),
    ],
  ] as const;

  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">{m.pipeline_title()}</h3>
      <dl className="divide-y divide-slate-200 rounded-lg border border-slate-200 px-3 text-sm dark:divide-slate-700 dark:border-slate-700">
        {rows.map(([label, value]) => (
          <div key={label} className="flex justify-between gap-3 py-1.5">
            <dt className="text-slate-600 dark:text-slate-400">{label}</dt>
            <dd className="min-w-0 text-right font-mono text-xs break-words tabular-nums">
              {value}
            </dd>
          </div>
        ))}
      </dl>
      <p className="text-xs text-slate-500 dark:text-slate-400">{m.pipeline_note()}</p>
    </section>
  );
}
