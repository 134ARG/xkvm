import { useRef } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { useHidStore, useRTCStore, useSettingsStore, useMacrosStore } from "../src/hooks/stores";
import { doRpcHidHandshake, useHidRpc } from "../src/hooks/useHidRpc";
import useMouse from "../src/hooks/useMouse";
import { useJsonRpc } from "../src/hooks/useJsonRpc";
import { getBackendUpdateStatus } from "../src/utils/backendUpdate";

class Channel extends EventTarget {
  readyState = "open";
  sent = [];
  send(data) {
    this.sent.push(typeof data === "string" ? JSON.parse(data) : Array.from(data));
  }
  receive(...bytes) {
    this.dispatchEvent(new MessageEvent("message", { data: Uint8Array.from(bytes).buffer }));
  }
}

const unlocked = () => false;
const noop = () => {};
function Controls() {
  useHidRpc();
  useHidRpc();
  const frame = useRef(null);
  useMouse(frame, unlocked, false, noop);
  return <div ref={frame} style={{ width: 960, height: 540 }} />;
}

export function exercise(version) {
  const reliable = new Channel(),
    motion = new Channel(),
    legacy = new Channel();
  const rtc = useRTCStore.getState();
  rtc.setRpcDataChannel(legacy);
  rtc.setRpcHidChannel(reliable);
  rtc.setRpcHidUnreliableChannel(motion);
  doRpcHidHandshake(reliable, rtc.setRpcHidProtocolVersion);
  reliable.receive(1, version);

  const root = createRoot(document.getElementById("root"));
  flushSync(() => root.render(<Controls />));
  let updates = 0;
  const unsubscribe = useHidStore.subscribe(() => updates++);
  reliable.receive(0x32, 2);
  reliable.receive(0x33, 1, 4, 0, 0, 0, 0, 0);
  reliable.receive(0x34, 1, 1);

  const frame = document.querySelector("#root div");
  const move = (x, buttons) =>
    frame.dispatchEvent(new MouseEvent("mousemove", { clientX: x, clientY: 270, buttons }));
  const scroll = () => frame.dispatchEvent(new WheelEvent("wheel", { deltaX: 100, deltaY: -200 }));
  move(480, 0);
  move(490, 0);
  scroll(); // flush coalesced motion
  move(490, 8);
  window.dispatchEvent(new Event("blur"));
  useSettingsStore.getState().setInvertScroll(true);
  scroll();
  motion.readyState = "closed";
  move(490, 0);
  scroll();
  root.unmount();
  const replyUpdates = updates;
  const replacement = new Channel();
  rtc.setRpcHidChannel(replacement);
  doRpcHidHandshake(replacement, rtc.setRpcHidProtocolVersion);
  replacement.receive(1, version);
  const afterSwitch = updates;
  reliable.receive(0x32, 1);
  reliable.dispatchEvent(new Event("close"));
  unsubscribe();
  return {
    updates: replyUpdates,
    staleUpdates: updates - afterSwitch,
    paste: useHidStore.getState().isPasteInProgress,
    version: useRTCStore.getState().rpcHidProtocolVersion,
    reliable: reliable.sent,
    motion: motion.sent,
    legacy: legacy.sent,
  };
}

// Exercise both entry points on the same store, including the handover that
// happens before React commits the first render of the replacement channel.
export async function exerciseRpc() {
  const root = createRoot(document.getElementById("root"));
  const events = [];
  const replies = [];
  let controls;
  function Controls() {
    controls = useJsonRpc(event => events.push(event.method));
    useJsonRpc(event => events.push(event.method));
    useJsonRpc();
    return null;
  }
  flushSync(() => root.render(<Controls />));

  const channel = new Channel();
  let listeners = 0;
  channel.addEventListener = function (type, ...args) {
    if (type === "message") listeners++;
    EventTarget.prototype.addEventListener.call(this, type, ...args);
  };
  const push = (target, fields) => {
    const data = JSON.stringify({ jsonrpc: "2.0", ...fields });
    target.dispatchEvent(new MessageEvent("message", { data }));
  };
  const rtc = useRTCStore.getState();
  flushSync(() => {
    rtc.setRpcDataChannel(channel);
    push(channel, { method: "videoInputState" });
  });
  const first = controls;
  first.send("getATXState", {}, reply => replies.push(reply.result));
  const update = getBackendUpdateStatus();
  const macros = useMacrosStore.getState().loadMacros();
  const [atx, state, load] = channel.sent;
  push(channel, {
    id: load.id,
    result: [
      { id: "second", sort_order: 1 },
      { id: "first", sort_order: 0 },
    ],
  });
  push(channel, { id: state.id, result: { phase: "checking" } });
  push(channel, { id: atx.id, result: true });
  await macros;

  const replacement = new Channel();
  const pending = controls.call("setVFDConfig", {});
  flushSync(() => rtc.setRpcDataChannel(replacement));
  first.send("resetConfig", {}, reply => replies.push(reply.error.code));
  push(channel, { method: "otherSessionConnected" });
  push(replacement, { method: "usbState" });
  flushSync(() => replacement.dispatchEvent(new Event("close")));
  root.unmount();
  const afterUnmount = new Channel();
  rtc.setRpcDataChannel(afterUnmount);
  push(afterUnmount, { method: "afterUnmount" });
  rtc.setRpcDataChannel(null);
  return {
    listeners,
    events,
    replies,
    update: await update,
    macros: useMacrosStore.getState().macros.map(m => m.id),
    disconnected: await pending.catch(error => error.code),
    ready: controls.ready,
    replayed: replacement.sent.length,
  };
}
