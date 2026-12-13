import { useState } from "react";

import { useJsonRpc } from "@hooks/useJsonRpc";
import Checkbox from "@components/Checkbox";
import { Button } from "@components/Button";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsItem } from "@components/SettingsItem";
import { m } from "@localizations/messages.js";
import notifications from "@/notifications";
import { defaults, playoutStatus, playoutValue, frequency, type SenderState } from "@/video/tuning";

export default function VideoTuningControls({
  tuning,
  playout,
  activeCodec,
  clock,
  pipeline,
}: SenderState) {
  const { send } = useJsonRpc();
  const [saved, setSaved] = useState(tuning);
  const [draft, setDraft] = useState(tuning);
  const [saving, setSaving] = useState(false);
  const cap = draft.video_quality_factor;
  const isVbr = draft.video_rate_control === "vbr";
  const dirty = Object.keys(saved).some(
    key => saved[key as keyof typeof saved] !== draft[key as keyof typeof draft],
  );
  // WebKit can use zero render timestamps for every 0–N ms option.
  // Entering that mode on an existing timeline can stall presentation;
  // leaving it can retain the last hint. Start a fresh receiver either way.
  const reconnect =
    saved.video_codec !== draft.video_codec ||
    (!!playout.id &&
      (saved.video_playout_max_ms === null) !== (draft.video_playout_max_ms === null));

  function apply() {
    setSaving(true);
    void send("setVideoTuning", { settings: draft }, resp => {
      setSaving(false);
      if ("error" in resp) {
        notifications.error(m.video_apply_error({ error: resp.error.data || resp.error.message }));
        return;
      }
      setSaved(draft);
      if (reconnect) window.location.reload();
      else notifications.success(m.video_applied());
    });
  }

  return (
    <fieldset disabled={saving} className="space-y-4">
      <div className="grid grid-cols-3 gap-2 rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-xs dark:border-slate-700 dark:bg-slate-800/50">
        {[
          [
            m.video_active_codec(),
            activeCodec == null ? "—" : activeCodec === 1 ? "H.265" : "H.264",
          ],
          [m.video_venc_clock(), frequency(clock?.currentHz)],
          [m.video_active_retry(), pipeline?.maxReencode ?? "—"],
        ].map(([label, value]) => (
          <div key={label}>
            <div className="text-slate-500 dark:text-slate-400">{label}</div>
            <div className="mt-1 text-sm font-semibold tabular-nums">{value}</div>
          </div>
        ))}
      </div>
      <SettingsItem title={m.video_codec_title()} description={m.video_codec_description()}>
        <SelectMenuBasic
          size="SM"
          label=""
          value={String(draft.video_codec)}
          onChange={e => setDraft({ ...draft, video_codec: Number(e.target.value) })}
          options={[
            { value: "-1", label: m.video_codec_auto() },
            { value: "0", label: m.video_codec_h264_avc() },
            { value: "1", label: m.video_codec_h265_hevc() },
          ]}
        />
      </SettingsItem>
      <SettingsItem title={m.video_rc()} description={m.video_rc_help()}>
        <SelectMenuBasic
          size="SM"
          label=""
          value={draft.video_rate_control}
          onChange={e =>
            setDraft({ ...draft, video_rate_control: e.target.value === "vbr" ? "vbr" : "cbr" })
          }
          options={[
            { value: "vbr", label: "VBR" },
            { value: "cbr", label: "CBR" },
          ]}
        />
      </SettingsItem>
      <SettingsItem
        title={isVbr ? m.video_cap() : m.video_target()}
        description={
          isVbr
            ? m.video_vbr_target({ kbps: Math.floor(cap / 2) })
            : m.video_stream_quality_description()
        }
      >
        <div className="flex items-center gap-3">
          <input
            type="range"
            min="1000"
            max="20000"
            step="100"
            value={cap}
            onChange={e => setDraft({ ...draft, video_quality_factor: Number(e.target.value) })}
            className="h-2 w-40 cursor-pointer appearance-none rounded-lg bg-gray-200 accent-blue-600 dark:bg-gray-700"
          />
          <span className="min-w-[90px] text-sm tabular-nums">{cap} kbps</span>
        </div>
      </SettingsItem>
      <SettingsItem title="GOP" description={m.video_gop_help()}>
        <SelectMenuBasic
          size="SM"
          label=""
          value={String(draft.video_gop)}
          onChange={e => setDraft({ ...draft, video_gop: Number(e.target.value) })}
          options={[30, 60, 120, 300].map(n => ({ value: String(n), label: String(n) }))}
        />
      </SettingsItem>
      <h3 className="border-t border-slate-200 pt-3 text-sm font-semibold dark:border-slate-700">
        RKVENC
      </h3>
      <SettingsItem
        title={m.video_boost()}
        description={
          !clock?.available
            ? m.environment_metrics_unsupported()
            : m.video_boost_help({ frequency: frequency(clock.maximumHz) })
        }
      >
        <Checkbox
          checked={!!clock?.available && draft.video_performance_mode}
          disabled={!clock?.available}
          onChange={e => setDraft({ ...draft, video_performance_mode: e.currentTarget.checked })}
        />
      </SettingsItem>
      {clock?.failed && (
        <p role="status" className="text-xs text-amber-600 dark:text-amber-400">
          {m.video_clock_error()}
        </p>
      )}
      <SettingsItem title={m.video_reencode()} description={m.video_retry_help()}>
        <SelectMenuBasic
          size="SM"
          label=""
          value={String(draft.video_max_reencode)}
          onChange={e => setDraft({ ...draft, video_max_reencode: Number(e.target.value) })}
          options={[0, 1, 2, 3].map(n => ({ value: String(n), label: String(n) }))}
        />
      </SettingsItem>
      <h3 className="border-t border-slate-200 pt-3 text-sm font-semibold dark:border-slate-700">
        WebRTC
      </h3>
      <SettingsItem title="RTP Pacing" description={m.video_pacing_help()}>
        <SelectMenuBasic
          size="SM"
          label=""
          value={String(draft.video_pacing_ms)}
          onChange={e => setDraft({ ...draft, video_pacing_ms: Number(e.target.value) })}
          options={[0, 2, 4, 8].map(n => ({ value: String(n), label: n + " ms" }))}
        />
      </SettingsItem>
      <SettingsItem
        title="RTP Playout Delay"
        description={playoutStatus(playout) + " · " + m.video_playout_help()}
      >
        <SelectMenuBasic
          size="SM"
          label=""
          value={playout.id ? String(draft.video_playout_max_ms ?? "auto") : "auto"}
          disabled={!playout.id}
          onChange={e =>
            setDraft({
              ...draft,
              video_playout_max_ms: e.target.value === "auto" ? null : Number(e.target.value),
            })
          }
          options={[null, 0, 10, 20, 50].map(n => ({
            value: String(n ?? "auto"),
            label: playoutValue(n),
            disabled: n !== null && !playout.id,
          }))}
        />
      </SettingsItem>
      <div className="flex flex-wrap justify-end gap-2">
        <Button
          type="button"
          theme="light"
          size="SM"
          text={m.video_reset_to_default()}
          onClick={() =>
            setDraft({
              ...defaults,
              video_performance_mode: clock?.available
                ? defaults.video_performance_mode
                : saved.video_performance_mode,
              // This device-wide preference may belong to a different, capable client.
              video_playout_max_ms: playout.id
                ? defaults.video_playout_max_ms
                : saved.video_playout_max_ms,
            })
          }
        />
        <Button
          type="button"
          theme="primary"
          size="SM"
          loading={saving}
          disabled={saving || !dirty}
          text={reconnect ? m.video_apply_reconnect() : m.video_apply()}
          onClick={apply}
        />
      </div>
    </fieldset>
  );
}
