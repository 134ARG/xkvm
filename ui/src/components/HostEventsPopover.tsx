import { lazy, Suspense } from "react";
import { PopoverButton } from "@headlessui/react";
import { LuHistory, LuX } from "react-icons/lu";

import { StatusPopover } from "@components/StatusPopover";
import { m } from "@localizations/messages.js";

const HostEventTimeline = lazy(() => import("@components/popovers/HostEventTimeline"));

export function HostEventsPopover({ recovery = false }: { recovery?: boolean }) {
  return (
    <StatusPopover
      title={m.host_events_title()}
      size={recovery ? "SM" : "XS"}
      label={
        <>
          <LuHistory className="size-3.5 shrink-0" />
          <span>{recovery ? m.host_events_title() : m.host_events_short()}</span>
        </>
      }
      panelClassName="flex h-[min(640px,80dvh)] w-[460px] flex-col text-sm text-slate-900 select-text dark:text-slate-100"
    >
      <div className="flex items-center justify-between pt-2 pr-2 pl-4">
        <h2 className="font-semibold">{m.host_events_title()}</h2>
        <PopoverButton
          aria-label={m.close()}
          className="rounded-sm p-1.5 text-slate-500 hover:bg-slate-100 dark:text-slate-400 dark:hover:bg-slate-800"
        >
          <LuX className="size-4" />
        </PopoverButton>
      </div>
      <Suspense fallback={<p className="py-6 text-center">{m.loading()}</p>}>
        <HostEventTimeline />
      </Suspense>
    </StatusPopover>
  );
}
