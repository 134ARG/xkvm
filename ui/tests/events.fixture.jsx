import { createRoot } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { overwriteGetLocale } from "@localizations/runtime.js";
import { FocusTrap } from "focus-trap-react";
import { useRTCStore, useUiStore } from "@hooks/stores";
import { Button } from "@components/Button";
import { EnvironmentMetricsBadge } from "@components/EnvironmentMetricsBadge";
import { ATXPowerControlBadge } from "@components/ATXPowerControlBadge";
import { HostEventsPopover } from "@components/HostEventsPopover";
import { m } from "@localizations/messages.js";
import "../src/index.css";
import HostEventSettings from "../src/routes/devices.$id.settings.events";

function Toolbar() {
  const paused = useUiStore(s => s.statusPopoverOpen);
  return (
    <>
      <FocusTrap
        paused={paused}
        focusTrapOptions={{
          allowOutsideClick: true,
          escapeDeactivates: false,
          fallbackFocus: "#videoFocusTrap",
        }}
      >
        <div className="absolute top-0">
          <button id="videoFocusTrap" tabIndex={-1} />
        </div>
      </FocusTrap>
      <div className="flex items-center justify-end gap-x-2 border-b border-slate-800/20 bg-white px-4 py-1.5 dark:border-slate-300/20 dark:bg-slate-900">
        <EnvironmentMetricsBadge />
        <ATXPowerControlBadge />
        <HostEventsPopover />
        <Button size="XS" theme="light" text={m.action_bar_settings()} />
      </div>
      <div id="video" className="h-96 w-full bg-slate-100 dark:bg-slate-800" />
    </>
  );
}

export function mount(view, lang) {
  overwriteGetLocale(() => lang);
  const entries = [
    ["hdmi.restored", "1920×1080 @ 60.00 Hz", "no_signal", 12400],
    ["hdmi.no_signal", "", "1920×1080 @ 60.00 Hz"],
    ["power.request", "reset"],
    ["usb.resumed"],
    ["usb.suspended"],
    ["media.mounted", "Fedora-Workstation.iso"],
    ["hdmi.mode", "1920×1080 @ 60.00 Hz", "1280×720 @ 60.00 Hz"],
    ["power.on"],
    ["xkvm.started", "0.2.5"],
  ].map(([kind, value, previous, durationMs], i) => ({
    id: 9 - i,
    at: Date.UTC(2026, 11, i < 5 ? 20 : 19, 12, 34, 10) - (i === 1 ? 12400 : i * 60000),
    kind,
    value,
    previous,
    durationMs,
    snapshot: {
      power: "on",
      usb: "connected",
      hdmi: kind === "hdmi.no_signal" ? "no_signal" : "1920×1080 @ 60.00 Hz",
    },
  }));
  const calls = [];
  window.calls = calls;
  window.entries = entries;
  let config = { enabled: true, maxDays: 30, maxMiB: 32 };
  const channel = new EventTarget();
  channel.readyState = "open";
  channel.send = data => {
    const { method, id, params } = JSON.parse(data);
    const live = {
      getEnvironmentMetrics: {
        caseTemperatureC: 24.5,
        caseHumidityPercent: 46,
        socTemperatureC: 43.6,
      },
      getVFDHostMetrics: { connected: true, transport: "usb" },
      getATXState: { atxStateAvailable: true, power: true, hdd: false },
    };
    if (method in live) {
      queueMicrotask(() =>
        channel.dispatchEvent(
          new MessageEvent("message", { data: JSON.stringify({ result: live[method], id }) }),
        ),
      );
      return;
    }
    calls.push({ method, params });
    const q = params.query ?? {};
    if (method === "setHostEventConfig") config = params.settings;
    const list = entries.filter(
      e => (!q.before || e.id < q.before) && (!q.after || e.id > q.after),
    );
    const result = {
      config,
      events: q.statusOnly ? [] : list.slice(0, 6),
      more: list.length > 6,
      count: entries.length,
      bytes: 3924,
      oldest: 1,
    };
    queueMicrotask(() =>
      channel.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ result, id }) })),
    );
  };
  useRTCStore.getState().setRpcDataChannel(channel);
  const router = createMemoryRouter([
    { path: "/", element: view === "settings" ? <HostEventSettings /> : <Toolbar /> },
  ]);
  const root = createRoot(document.getElementById("root"));
  root.render(<RouterProvider router={router} />);
  window.unmount = () => root.unmount();
}
