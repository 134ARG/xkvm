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
  const {
    reportAbsMouseEvent,
    reportRelMouseEvent,
    reportWheelEvent,
    rpcHidReady,
    rpcHidProtocolVersion,
  } = useHidRpc();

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
        const { invertScroll, scrollThrottling } = useSettingsStore.getState();
        const direction = invertScroll ? -1 : 1;
        const y = -direction * wheelSteps(e.deltaY);
        const x = direction * wheelSteps(e.deltaX);
        if (!x && !y) return;
        if (rpcHidReady && (rpcHidProtocolVersion ?? 0) >= 2) reportWheelEvent(y, x);
        else if (y) void send("wheelReport", { wheelY: y });
        else return;
        nextScroll = now + scrollThrottling;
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
    reportWheelEvent,
    rpcHidReady,
    rpcHidProtocolVersion,
  ]);
}
