import assert from "node:assert/strict";
import test from "node:test";
import { addRemoteCandidate, applyRemoteDescription } from "../src/utils/remoteIce.ts";

const answer = { type: "answer", sdp: "test" };

function peer() {
  return {
    signalingState: "have-local-offer",
    remoteDescription: null,
    added: [],
    async setRemoteDescription(description) {
      this.remoteDescription = description;
    },
    async addIceCandidate({ candidate }) {
      this.added.push(candidate);
    },
  };
}

test("trickled candidates wait for the answer to finish, then pass through in order", async () => {
  const pc = peer();
  addRemoteCandidate(pc, { candidate: "before" });
  const applying = applyRemoteDescription(pc, answer);
  addRemoteCandidate(pc, { candidate: "during" });
  assert.deepEqual(pc.added, []);
  await applying;
  addRemoteCandidate(pc, { candidate: "after" });
  assert.deepEqual(pc.added, ["before", "during", "after"]);
});

test("closing during setup drops queued candidates without affecting a retry", async () => {
  const first = peer();
  const retry = peer();
  addRemoteCandidate(first, { candidate: "old" });
  const applying = applyRemoteDescription(first, answer);
  first.signalingState = "closed";
  addRemoteCandidate(first, { candidate: "late" });
  addRemoteCandidate(retry, { candidate: "new" });
  await Promise.all([applying, applyRemoteDescription(retry, answer)]);
  assert.deepEqual(first.added, []);
  assert.deepEqual(retry.added, ["new"]);
});

test("one rejected candidate does not discard a usable candidate", async t => {
  const warn = t.mock.method(console, "warn", () => {});
  const pc = peer();
  t.mock.method(
    pc,
    "addIceCandidate",
    async () => {
      throw new Error("invalid candidate");
    },
    { times: 1 },
  );
  addRemoteCandidate(pc, { candidate: "bad" });
  addRemoteCandidate(pc, { candidate: "usable" });
  await applyRemoteDescription(pc, answer);
  assert.deepEqual(pc.added, ["usable"]);
  assert.equal(warn.mock.callCount(), 1);
});
