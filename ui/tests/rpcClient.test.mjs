import assert from "node:assert/strict";
import { getEventListeners } from "node:events";
import test from "node:test";
import {
  JsonRpcClient,
  RpcDisconnected,
  RpcMethodNotFound,
  RpcTimeout,
} from "../src/utils/jsonrpc.ts";

class Channel extends EventTarget {
  readyState = "open";
  sent = [];
  send(data) {
    this.sent.push(JSON.parse(data));
  }
  receive(fields) {
    const data = JSON.stringify({ jsonrpc: "2.0", ...fields });
    this.dispatchEvent(new MessageEvent("message", { data }));
  }
}

function setup(t) {
  const channel = new Channel();
  const disconnected = t.mock.fn();
  const rpc = new JsonRpcClient(() => "", disconnected);
  rpc.setChannel(channel);
  t.after(() => rpc.setChannel(null));
  return { rpc, channel, disconnected };
}

test("one listener routes events and out-of-order replies to both APIs", async t => {
  const { rpc, channel } = setup(t);
  const a = t.mock.fn();
  const b = t.mock.fn();
  const unsub = rpc.subscribe(a);
  rpc.subscribe(b);
  const cb = t.mock.fn();
  rpc.send(channel, "getATXState", {}, cb);
  const result = rpc.call("getHostEvents", { query: { before: 7 } });
  rpc.send(channel, "wheelReport", { wheelY: 2 });
  const [first, second, mouse] = channel.sent;
  assert.equal(new Set(channel.sent.map(r => r.id)).size, 3);
  assert.deepEqual(second.params, { query: { before: 7 } });
  assert.equal(getEventListeners(channel, "message").length, 1);
  channel.receive({ id: second.id, result: { count: 3 } });
  channel.receive({ id: mouse.id });
  channel.receive({ method: "atxState", params: { power: true } });
  unsub();
  channel.receive({ method: "otherSessionConnected" });
  channel.receive({ id: first.id, result: false });
  channel.receive({ id: first.id, result: true });
  assert.deepEqual(await result, { count: 3 });
  assert.equal(cb.mock.callCount(), 1);
  assert.equal(cb.mock.calls[0].arguments[0].result, false);
  assert.equal(a.mock.callCount(), 1);
  assert.equal(b.mock.callCount(), 2);
  assert.deepEqual(a.mock.calls[0].arguments[0].params, { power: true });
});

test("Go void replies, malformed frames and server error codes", async t => {
  const { rpc, channel } = setup(t);
  const saving = rpc.call("setKeyboardMacros");
  const reading = rpc.call("getHostEvents");
  const [one, two] = channel.sent;
  channel.dispatchEvent(new MessageEvent("message", { data: "not json" }));
  channel.receive({ id: two.id, error: null });
  channel.receive({ id: one.id });
  channel.receive({ id: two.id, error: { code: RpcMethodNotFound, message: "Missing" } });
  assert.equal(await saving, undefined);
  await assert.rejects(reading, { code: RpcMethodNotFound, message: "Missing" });
});

test("channel replacement settles old requests without replaying them on the new peer", async t => {
  const { rpc, channel, disconnected } = setup(t);
  const event = t.mock.fn();
  const saved = t.mock.fn();
  rpc.subscribe(event);
  rpc.send(channel, "setVFDConfig", {}, saved);
  const action = rpc.call("setATXPowerAction");
  const next = new Channel();
  rpc.setChannel(next);
  rpc.setChannel(next);
  await assert.rejects(action, { code: RpcDisconnected });
  assert.equal(saved.mock.calls[0].arguments[0].error.code, RpcDisconnected);
  await assert.rejects(rpc.call("setKeyboardMacros", {}, { channel }), { code: RpcDisconnected });
  assert.equal(next.sent.length, 0);
  for (const kind of ["message", "error", "close"]) {
    assert.equal(getEventListeners(channel, kind).length, 0);
    assert.equal(getEventListeners(next, kind).length, 1);
  }
  const query = rpc.call("getVideoState");
  channel.dispatchEvent(new Event("close"));
  channel.receive({ method: "otherSessionConnected" });
  channel.receive({ id: next.sent[0].id, result: "stale" });
  next.receive({ id: next.sent[0].id, result: "current" });
  assert.equal(await query, "current");
  assert.equal(event.mock.callCount(), 0);
  assert.equal(disconnected.mock.callCount(), 0);
});

for (const kind of ["close", "error"]) {
  test(kind + " clears pending calls and fails disconnected writes exactly once", async t => {
    const { rpc, channel, disconnected } = setup(t);
    const cb = t.mock.fn();
    const pending = rpc.call("getNetworkState");
    rpc.send(channel, "setVFDConfig", {}, cb);
    channel.dispatchEvent(new Event(kind));
    channel.dispatchEvent(new Event("close"));
    await assert.rejects(pending, { code: RpcDisconnected });
    assert.equal(disconnected.mock.callCount(), 1);
    assert.equal(cb.mock.callCount(), 1);
    assert.equal(cb.mock.calls[0].arguments[0].error.code, RpcDisconnected);
    await assert.rejects(rpc.call("resetConfig"), { code: RpcDisconnected });
    rpc.send(null, "setVUConfig", {}, cb);
    assert.equal(cb.mock.callCount(), 2);
    assert.equal(channel.sent.length, 2);
  });
}

test("timeout, cancellation and send failure ignore late replies", async t => {
  const { rpc, channel } = setup(t);
  const cb = t.mock.fn();
  rpc.send(channel, "setVUConfig", {}, cb, { timeoutMs: 5 });
  await assert.rejects(rpc.call("getNetworkState", {}, { timeoutMs: 10 }), { code: RpcTimeout });
  assert.equal(cb.mock.calls[0].arguments[0].error.code, RpcTimeout);
  const controller = new AbortController();
  const report = rpc.call("keyboardReport", {}, { signal: controller.signal });
  controller.abort();
  await assert.rejects(report, /aborted/);
  await assert.rejects(rpc.call("keyboardReport", {}, { signal: controller.signal }), /aborted/);
  assert.equal(getEventListeners(controller.signal, "abort").length, 0);
  assert.equal(channel.sent.length, 3);
  channel.send = () => {
    throw new Error("closing");
  };
  await assert.rejects(rpc.call("setVFDConfig"), { code: RpcDisconnected });
  for (const { id } of channel.sent) channel.receive({ id, result: "late" });
  assert.equal(cb.mock.callCount(), 1);
});

test("failsafe applies to callback and Promise calls without blocking unrelated methods", async () => {
  const rpc = new JsonRpcClient(
    () => "video",
    () => {},
  );
  const channel = new Channel();
  rpc.setChannel(channel);
  let response;
  rpc.send(channel, "getEDID", {}, reply => {
    response = reply;
  });
  assert.equal(response.error.code, -32000);
  await assert.rejects(rpc.call("setVideoTuning"), { code: -32000 });
  const result = rpc.call("getUSBState");
  assert.equal(channel.sent.length, 1);
  channel.receive({ id: channel.sent[0].id, result: "configured" });
  assert.equal(await result, "configured");
  rpc.setChannel(null);
});
