import { useEffect, useRef, useState } from "react";

import { callJsonRpc } from "@/utils/jsonrpc";
import { useRTCStore } from "./stores";
import { RpcMethodNotFound } from "./useJsonRpc";

export interface EventLogConfig {
  enabled: boolean;
  maxDays: number;
  maxMiB: number;
}
export interface HostEvent {
  id: number;
  at: number;
  kind: string;
  previous?: string;
  value?: string;
  durationMs?: number;
  snapshot: { power?: string; hdmi?: string; usb?: string };
}

export interface EventPage {
  config: EventLogConfig;
  events: HostEvent[];
  oldest: number;
  more: boolean;
  count: number;
  bytes: number;
  dropped: number;
  storageError: boolean;
}

export async function eventRequest(query: {
  before?: number;
  after?: number;
  statusOnly?: boolean;
}) {
  const response = await callJsonRpc<EventPage>({ method: "getHostEvents", params: { query } });
  if (response.error) throw response.error;
  return response.result;
}

export async function saveEventConfig(settings: EventLogConfig) {
  const response = await callJsonRpc<EventPage>({
    method: "setHostEventConfig",
    params: { settings },
  });
  if (response.error) throw response.error;
  return response.result;
}

// Read only while the event window is open. A cursor is an event ID,
// not an offset: appends must not shift an older page under the reader.
export function useHostEvents() {
  const channel = useRTCStore(s => s.rpcDataChannel);
  const [snapshot, setSnapshot] = useState<{ channel: RTCDataChannel; page: EventPage }>();
  const [failed, setFailed] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const load = useRef<((older: boolean) => void) | null>(null);

  useEffect(() => {
    if (channel?.readyState !== "open") return;
    let disposed = false;
    let busy = false;
    let timer: number | undefined;
    let entries: HostEvent[] = [];
    const fetchPage = async (older: boolean) => {
      if (busy || disposed || channel.readyState !== "open") return;
      busy = true;
      window.clearTimeout(timer);
      let poll = true;
      if (older) setLoadingOlder(true);
      try {
        const next = await eventRequest(
          older ? { before: entries.at(-1)?.id } : { after: entries[0]?.id },
        );
        if (disposed) return;
        // If a burst spans multiple pages, restart at the latest page rather
        // than silently skipping the gap. Older entries remain pageable.
        if (!next.oldest || (!older && next.more)) entries = [];
        else if (entries.length && entries[entries.length - 1].id < next.oldest)
          entries = entries.filter(e => e.id >= next.oldest);
        if (next.events.length) {
          entries = older ? [...entries, ...next.events] : [...next.events, ...entries];
        }
        setSnapshot({ channel, page: { ...next, events: entries } });
        setFailed(false);
      } catch (error) {
        // An older backend will not acquire the method until it reconnects.
        if ((error as { code?: number })?.code === RpcMethodNotFound) poll = false;
        if (!disposed) setFailed(true);
      } finally {
        busy = false;
        if (!disposed) {
          setLoadingOlder(false);
          if (poll) timer = window.setTimeout(() => void fetchPage(false), 2500);
        }
      }
    };
    load.current = fetchPage;
    void fetchPage(false);
    return () => {
      disposed = true;
      load.current = null;
      window.clearTimeout(timer);
    };
  }, [channel]);
  return {
    page: snapshot?.channel === channel ? snapshot?.page : undefined,
    failed: failed || channel?.readyState !== "open",
    loadingOlder,
    loadOlder: () => load.current?.(true),
    refresh: () => load.current?.(false),
  };
}
