import { useEffect, type RefObject } from "react";

import { useJsonRpc } from "./useJsonRpc";
import { useHidRpc } from "./useHidRpc";
import { useMouseStore, useSettingsStore } from "./stores";
import { listenForMouseMotion, sendRelative, wheelSteps } from "./mouseMotion";

export default function useMouse(
  frameRef: RefObject<HTMLDivElement | null>,
  isLocked: () => boolean,
  lockActive: boolean,
  requestLock: (reason: string) => void,
) {
  const mouseMode = useSettingsStore(s => s.mouseMode);
  const { send } = useJsonRpc();
  const { reportAbsMouseEvent, reportRelMouseEvent, rpcHidReady } = useHidRpc();

  useEffect(() => {
    const frame = frameRef.current;
    if (!frame) return;
    const relative = mouseMode === "relative";
    const lock = () => {
      if (!isLocked()) requestLock("video frame click");
    };
    if (relative) frame.addEventListener("click", lock);
    let nextScroll = 0;
    const sendDelta = (dx: number, dy: number, buttons: number) => {
      if (rpcHidReady) reportRelMouseEvent(dx, dy, buttons);
      else void send("relMouseReport", { dx, dy, buttons });
    };
    const stop = listenForMouseMotion(frame, {
      relative,
      isLocked,
      send(x, y, buttons) {
        if (relative) sendRelative(x, y, buttons, sendDelta);
        else if (rpcHidReady) reportAbsMouseEvent(x, y, buttons);
        else void send("absMouseReport", { x, y, buttons });
        if (useSettingsStore.getState().debugMode) {
          const debug = useMouseStore.getState();
          if (relative) debug.setMouseMove({ x, y, buttons });
          else debug.setMousePosition(x, y);
        }
      },
      wheel(e) {
        const now = performance.now();
        if (now < nextScroll) return;
        const y = -wheelSteps(e.deltaY);
        if (!y) return;
        void send("wheelReport", { wheelY: y });
        nextScroll = now + useSettingsStore.getState().scrollThrottling;
      },
    });
    return () => {
      frame.removeEventListener("click", lock);
      stop();
    };
    // Tauri cursor grabs change lockActive without a DOM pointerlockchange.
  }, [
    frameRef,
    mouseMode,
    isLocked,
    lockActive,
    requestLock,
    send,
    reportAbsMouseEvent,
    reportRelMouseEvent,
    rpcHidReady,
  ]);
}
