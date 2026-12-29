import { useEffect, useState } from "react";

import { RpcTimeout } from "@/utils/jsonrpc";
import type { SenderState } from "@/video/tuning";
import { useJsonRpc } from "./useJsonRpc";

export function useDeviceVideoState() {
  const { send } = useJsonRpc();
  const [snapshot, setSnapshot] = useState<{ source: typeof send; value: SenderState }>();
  useEffect(() => {
    let active = true;
    let timer: number;
    const poll = () => {
      // Only poll while the panel is mounted. Never queue overlapping requests.
      void send("getVideoState", {}, resp => {
        if (!active) return;
        if ("error" in resp) {
          if (resp.error.code !== RpcTimeout) return;
        } else {
          setSnapshot({ source: send, value: resp.result as SenderState });
        }
        timer = window.setTimeout(poll, 1000);
      });
    };
    poll();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [send]);
  return snapshot?.source === send ? snapshot.value : undefined;
}
