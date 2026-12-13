import { useEffect, useState } from "react";

import { useJsonRpc } from "@hooks/useJsonRpc";
import { m } from "@localizations/messages.js";
import { type ReceiverStats } from "./videoStats";

const ms = (value?: number) => (value == null ? "—" : value.toFixed(1) + " ms");

interface Timing {
  mean: number;
  p95: number;
}
interface Pipeline {
  frames: number;
  queue?: Timing;
  encode?: Timing;
  ipc?: Timing;
  send?: Timing;
}
const timing = (t?: Timing) => (t ? ms(t.mean) + " / " + ms(t.p95) : "—");

function useDeviceTiming() {
  const [pipeline, setPipeline] = useState<Pipeline>();
  const { send } = useJsonRpc();
  useEffect(() => {
    let active = true;
    let timer: number;
    const poll = () => {
      // Only poll while this sidebar is open. Never queue overlapping requests.
      void send("getVideoState", {}, resp => {
        if (!active || "error" in resp) return;
        setPipeline((resp.result as { pipeline?: Pipeline }).pipeline);
        timer = window.setTimeout(poll, 1000);
      });
    };
    poll();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [send]);
  return pipeline;
}

export default function VideoPipelineStats({ receiver }: { receiver?: ReceiverStats }) {
  const pipeline = useDeviceTiming();
  const rows = [
    [
      m.video_codec_title(),
      [
        receiver?.codec,
        receiver?.width && receiver?.height ? `${receiver?.width}×${receiver?.height}` : null,
      ]
        .filter(Boolean)
        .join(" ") || "—",
    ],
    [m.pipeline_decoder(), receiver?.decoder || "—"],
    [m.pipeline_buffer(), ms(receiver?.buffer)],
    [m.pipeline_target_min(), [ms(receiver?.target), ms(receiver?.minimum)].join(" / ")],
    [m.pipeline_decode(), ms(receiver?.decode)],
    [m.pipeline_drops(), receiver?.drops ?? "—"],
    [
      m.pipeline_freezes(),
      [
        receiver?.freezes ?? "—",
        receiver?.freezeSeconds == null ? "—" : receiver?.freezeSeconds.toFixed(2) + " s",
      ].join(" / "),
    ],
    [
      "PLI / FIR / NACK",
      [receiver?.pli, receiver?.fir, receiver?.nack].map(x => x ?? "—").join(" / "),
    ],
  ] as const;

  const deviceRows = [
    [m.pipeline_capture(), timing(pipeline?.queue)],
    [m.pipeline_encode(), timing(pipeline?.encode)],
    ["Native IPC", timing(pipeline?.ipc)],
    [m.pipeline_send(), timing(pipeline?.send)],
  ] as const;
  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">{m.pipeline_title()}</h3>
      <TimingRows rows={rows} />
      {pipeline && (
        <>
          <h4 className="pt-2 text-xs font-semibold">
            {m.pipeline_device({ frames: pipeline.frames })}
          </h4>
          <TimingRows rows={deviceRows} />
        </>
      )}
      <p className="text-xs text-slate-500 dark:text-slate-400">{m.pipeline_note()}</p>
    </section>
  );
}

function TimingRows({ rows }: { rows: readonly (readonly [string, number | string])[] }) {
  return (
    <dl className="divide-y divide-slate-200 rounded-lg border border-slate-200 px-3 text-sm dark:divide-slate-700 dark:border-slate-700">
      {rows.map(([label, value]) => (
        <div key={label} className="flex justify-between gap-3 py-1.5">
          <dt className="text-slate-600 dark:text-slate-400">{label}</dt>
          <dd className="min-w-0 text-right font-mono text-xs break-words tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
