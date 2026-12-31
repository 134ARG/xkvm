import assert from "node:assert/strict";
import { getEventListeners } from "node:events";
import test from "node:test";
import { JsonRpcClient, RpcDisconnected, RpcTimeout } from "../src/utils/jsonrpc.ts";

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
  assert.notEqual(first.id, second.id);
  assert.equal("id" in mouse, false);
  assert.deepEqual(second.params, { query: { before: 7 } });
  assert.equal(getEventListeners(channel, "message").length, 1);
  channel.receive({ id: second.id, result: { count: 3 } });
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
