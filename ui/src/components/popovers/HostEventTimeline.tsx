import { useMemo, useState } from "react";
import {
  LuCable,
  LuChevronDown,
  LuCpu,
  LuDownload,
  LuHardDrive,
  LuHistory,
  LuMonitor,
  LuPower,
  LuSearch,
  LuTriangleAlert,
} from "react-icons/lu";

import { cx } from "@/cva.config";
import { Button } from "@components/Button";
import { useHostEvents, type HostEvent } from "@hooks/useHostEvents";
import { m } from "@localizations/messages.js";
import { getLocale } from "@localizations/runtime.js";

const icons = { power: LuPower, hdmi: LuMonitor, usb: LuCable, media: LuHardDrive, xkvm: LuCpu };
type Category = keyof typeof icons;
const warningKinds = new Set([
  "hdmi.no_signal",
  "hdmi.no_lock",
  "hdmi.out_of_range",
  "power.unavailable",
  "power.failed",
  "usb.disconnected",
  "usb.failed",
  "media.failed",
  "xkvm.failsafe",
  "xkvm.native_restart",
]);

function labels(): Record<string, string> {
  return {
    all: m.host_events_all(),
    power: m.host_events_power(),
    hdmi: "HDMI",
    usb: "USB",
    media: m.host_events_media(),
    xkvm: "XKVM",
    "xkvm.started": m.host_events_started(),
    "xkvm.stopping": m.host_events_stopping(),
    "xkvm.failsafe": m.host_events_failsafe(),
    "xkvm.native_restart": m.host_events_native_restart(),
    "power.on": m.host_events_power_on(),
    "power.off": m.host_events_power_off(),
    "power.unavailable": m.host_events_power_unavailable(),
    "power.restored": m.host_events_power_restored(),
    "power-short": m.host_events_power_short(),
    "power-long": m.host_events_power_long(),
    reset: m.host_events_reset(),
    "power.failed": m.host_events_power_failed(),
    "hdmi.no_signal": m.host_events_hdmi_no_signal(),
    "hdmi.no_lock": m.host_events_hdmi_no_lock(),
    "hdmi.out_of_range": m.host_events_hdmi_out_of_range(),
    "hdmi.mode": m.host_events_hdmi_mode(),
    "hdmi.restored": m.host_events_hdmi_restored(),
    "usb.connected": m.host_events_usb_connected(),
    "usb.disconnected": m.host_events_usb_disconnected(),
    "usb.suspended": m.host_events_usb_suspended(),
    "usb.resumed": m.host_events_usb_resumed(),
    "usb.enabled": m.host_events_usb_enabled(),
    "usb.disabled": m.host_events_usb_disabled(),
    "usb.failed": m.host_events_usb_failed(),
    "usb.reconfigured": m.host_events_usb_reconfigured(),
    "media.mounted": m.host_events_media_mounted(),
    "media.unmounted": m.host_events_media_unmounted(),
    "media.failed": m.host_events_media_failed(),
    on: m.host_events_on(),
    off: m.host_events_off(),
    unavailable: m.host_events_unknown(),
    no_signal: m.host_events_no_signal(),
    no_lock: m.host_events_no_lock(),
    out_of_range: m.host_events_out_of_range(),
    connected: m.host_events_connected(),
    disconnected: m.host_events_disconnected(),
    suspended: m.host_events_suspended(),
  };
}

function describe(event: HostEvent, names: Record<string, string>) {
  const { kind, value = "", previous = "", durationMs } = event;
  const action = kind === "power.request";
  const title = names[action ? value : kind] ?? kind;
  const current = kind.startsWith("media.") ? value : (names[value] ?? value);
  let detail = action || kind === "usb.failed" ? "" : current;
  if (kind === "hdmi.mode") detail = `${previous} → ${current}`;
  else if (kind.startsWith("hdmi.") && !value) detail = names[previous] ?? previous;
  if (durationMs) {
    const seconds = durationMs / 1000;
    const time =
      seconds < 60
        ? `${seconds.toFixed(1)} s`
        : seconds < 3600
          ? `${Math.floor(seconds / 60)} min ${Math.floor(seconds % 60)} s`
          : `${Math.floor(seconds / 3600)} h ${Math.floor(seconds / 60) % 60} min`;
    detail = [detail, m.host_events_duration({ time })].filter(Boolean).join(" · ");
  }
  return { title, detail };
}

function exportVisible(events: HostEvent[]) {
  const url = URL.createObjectURL(
    new Blob(
      events.map(e => JSON.stringify(e) + "\n"),
      { type: "application/x-ndjson" },
    ),
  );
  const a = document.createElement("a");
  a.download = "xkvm-events-" + Date.now() + ".jsonl";
  a.href = url;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const clock = new Intl.DateTimeFormat("en-GB", {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

export default function HostEventTimeline() {
  const { page, failed, loadingOlder, loadOlder, refresh } = useHostEvents();
  const [category, setCategory] = useState("all");
  const [search, setSearch] = useState("");
  const [warnings, setWarnings] = useState(false);
  const names = useMemo(() => labels(), []);
  const day = useMemo(
    () =>
      new Intl.DateTimeFormat(getLocale(), {
        year: "numeric",
        month: "short",
        day: "numeric",
        weekday: "short",
      }),
    [],
  );
  const visible = useMemo(() => {
    const needle = search.trim().toLocaleLowerCase();
    return (page?.events ?? []).flatMap(event => {
      const group = event.kind.split(".")[0] as Category;
      const warning = warningKinds.has(event.kind);
      if ((warnings && !warning) || (category !== "all" && category !== group)) return [];
      const { title, detail } = describe(event, names);
      const date = day.format(event.at);
      const time = clock.format(event.at);
      if (
        needle &&
        ![title, detail, date, time, event.kind].join(" ").toLocaleLowerCase().includes(needle)
      )
        return [];
      return [{ event, group, warning, title, detail, date, time }];
    });
  }, [category, search, warnings, page?.events, day, names]);
  const enabled = page?.config.enabled;
  const oldest = page?.events.at(-1)?.id;
  const hasMore = page && oldest && oldest > page.oldest;
  return (
    <>
      <div className="space-y-2 border-b border-slate-200 px-4 pt-2 pb-3 dark:border-slate-700">
        <div className="flex items-center gap-2">
          <label className="relative min-w-0 flex-1">
            <LuSearch className="pointer-events-none absolute top-2.5 left-2.5 size-4 text-slate-400" />
            <input
              type="search"
              aria-label={m.host_events_filter()}
              placeholder={m.host_events_filter()}
              value={search}
              onChange={e => setSearch(e.target.value)}
              className="h-9 w-full rounded-md border-slate-300 bg-transparent pr-2 pl-8 text-sm focus:border-blue-500 focus:ring-blue-500 dark:border-slate-600"
            />
          </label>
          <button
            type="button"
            aria-label={m.host_events_warnings()}
            title={m.host_events_warnings()}
            aria-pressed={warnings}
            onClick={() => setWarnings(v => !v)}
            className={cx(
              "rounded-md border p-2",
              warnings
                ? "border-amber-500 bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300"
                : "border-slate-300 text-slate-500 hover:bg-slate-100 dark:border-slate-600 dark:text-slate-300 dark:hover:bg-slate-800",
            )}
          >
            <LuTriangleAlert className="size-4" />
          </button>
          <button
            type="button"
            aria-label={m.host_events_download()}
            title={m.host_events_download()}
            disabled={!visible.length}
            onClick={() => exportVisible(visible.map(row => row.event))}
            className="rounded-md border border-slate-300 p-2 text-slate-600 hover:bg-slate-100 disabled:opacity-40 dark:border-slate-600 dark:text-slate-300 dark:hover:bg-slate-800"
          >
            <LuDownload className="size-4" />
          </button>
        </div>
        <div className="flex flex-wrap gap-1">
          {["all", ...Object.keys(icons)].map(key => (
            <button
              type="button"
              key={key}
              aria-pressed={key === category}
              onClick={() => setCategory(key)}
              className={cx(
                "rounded-md px-1.5 py-1 text-xs font-medium sm:px-2.5",
                key === category
                  ? "bg-blue-50 text-blue-700 dark:bg-blue-950 dark:text-blue-200"
                  : "text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800",
              )}
            >
              {names[key]}
            </button>
          ))}
        </div>
      </div>
      {failed && (
        <div
          role="alert"
          className="flex items-center justify-between gap-2 bg-amber-50 px-4 py-3 text-amber-900 dark:bg-amber-950 dark:text-amber-100"
        >
          {m.host_events_unavailable()}
          <Button size="XS" theme="light" text={m.retry()} onClick={refresh} />
        </div>
      )}
      {page?.storageError && (
        <p role="alert" className="px-4 pt-3 text-red-600 dark:text-red-300">
          {m.host_events_storage_error()}
        </p>
      )}
      {!!page?.dropped && (
        <p role="alert" className="px-4 pt-3 text-amber-700 dark:text-amber-300">
          {m.host_events_dropped({ count: page.dropped })}
        </p>
      )}
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pb-4">
        {!page && !failed && <p className="py-6 text-center">{m.loading()}</p>}
        {page && !visible.length && !failed && (
          <div className="space-y-2 py-10 text-center">
            <LuHistory className="mx-auto size-6 text-slate-400" />
            <p className="font-medium">
              {page.count ? m.host_events_no_results() : m.host_events_empty()}
            </p>
            {!page.count && (
              <p className="text-xs text-slate-500 dark:text-slate-400">
                {enabled ? m.host_events_empty_hint() : m.host_events_paused_hint()}
              </p>
            )}
          </div>
        )}
        {visible.map(({ event, group, warning, title, detail, date, time }, i) => {
          const Icon = icons[group] ?? LuHistory;
          const snapshot = event.snapshot;
          return (
            <div key={event.id}>
              {visible[i - 1]?.date !== date && (
                <h3 className="flex items-center gap-3 pt-4 pb-1 text-xs font-medium text-slate-500 dark:text-slate-400">
                  {date}
                  <span className="h-px flex-1 bg-slate-200 dark:bg-slate-700" />
                </h3>
              )}
              <details className="group">
                <summary className="flex cursor-pointer list-none items-start gap-2 rounded-md py-2.5 hover:bg-slate-50 sm:gap-3 dark:hover:bg-slate-800/50">
                  <time
                    dateTime={new Date(event.at).toISOString()}
                    className="pt-1 font-mono text-xs text-slate-500 tabular-nums dark:text-slate-400"
                  >
                    {time}
                  </time>
                  <span
                    className={cx(
                      "flex size-6 shrink-0 items-center justify-center rounded-full",
                      warning
                        ? "bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300"
                        : group === "power"
                          ? "bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300"
                          : "bg-blue-50 text-blue-600 dark:bg-blue-950 dark:text-blue-300",
                    )}
                  >
                    <Icon className="size-3.5" />
                  </span>
                  <div className="min-w-0 flex-1 pt-0.5">
                    <div className="flex items-center gap-1.5 font-medium">
                      {title}
                      {warning && (
                        <LuTriangleAlert
                          className="size-3.5 shrink-0 text-amber-600"
                          aria-label={m.host_events_warnings()}
                        />
                      )}
                    </div>
                    {detail && (
                      <div className="mt-1 text-xs break-words text-slate-500 dark:text-slate-400">
                        {detail}
                      </div>
                    )}
                  </div>
                  <LuChevronDown className="mt-1 size-4 shrink-0 text-slate-400 transition-transform group-open:rotate-180" />
                </summary>
                <div className="mb-2 space-y-2 rounded-md bg-slate-50 p-3 text-xs sm:ml-20 dark:bg-slate-800">
                  <div className="flex flex-wrap justify-between gap-1 text-slate-500 dark:text-slate-400">
                    <span>{m.host_events_state()}</span>
                    <span className="font-mono">
                      {time}.{String(event.at % 1000).padStart(3, "0")}
                    </span>
                  </div>
                  <dl className="space-y-1">
                    {(["power", "hdmi", "usb"] as const).map(key => (
                      <div key={key} className="flex justify-between gap-3">
                        <dt>{names[key]}</dt>
                        <dd>
                          {snapshot[key]
                            ? (names[snapshot[key]] ?? snapshot[key])
                            : m.host_events_unknown()}
                        </dd>
                      </div>
                    ))}
                  </dl>
                </div>
              </details>
            </div>
          );
        })}
        {hasMore ? (
          <div className="flex justify-center pt-3">
            <Button
              theme="light"
              size="SM"
              loading={loadingOlder}
              disabled={loadingOlder}
              onClick={loadOlder}
              text={m.host_events_earlier()}
            />
          </div>
        ) : null}
      </div>
      {page && (
        <div className="flex items-center justify-between gap-2 border-t border-slate-200 px-4 py-2.5 text-xs text-slate-500 dark:border-slate-700 dark:text-slate-400">
          <span className="flex items-center gap-1.5">
            <span
              className={cx(
                "size-2 rounded-full",
                enabled && !failed && !page.storageError ? "bg-emerald-500" : "bg-slate-400",
              )}
            />
            {enabled && !failed && !page.storageError
              ? m.host_events_recording()
              : m.host_events_paused()}
          </span>
          <span className="tabular-nums">
            {visible.length} / {page.count}
          </span>
        </div>
      )}
    </>
  );
}
