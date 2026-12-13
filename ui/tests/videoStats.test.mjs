import assert from "node:assert/strict";
import test from "node:test";
import { receiverStats } from "../src/components/sidebar/videoStats.ts";

const sample = {
  id: "inbound",
  ssrc: 100,
  totalDecodeTime: 1,
  framesDecoded: 50,
  jitterBufferEmittedCount: 100,
  jitterBufferDelay: 2,
};
test("uses the correct frame counter for each interval", () => {
  const result = receiverStats(
    sample,
    {
      ...sample,
      totalDecodeTime: 1.125,
      framesDecoded: 75,
      jitterBufferDelay: 2.5,
      jitterBufferEmittedCount: 150,
      framesDropped: 0,
    },
    "video/H265",
  );
  assert.equal(result.codec, "H265");
  assert.equal(result.decode, 5);
  assert.equal(result.buffer, 10);
  assert.equal(result.drops, 0);
  assert.equal(result.minimum, undefined);
});
test("no false zeroes at startup, stalls, resets and SSRC changes", () => {
  const next = { ...sample, framesDecoded: 60, totalDecodeTime: 1.5 };
  for (const prev of [
    undefined,
    next,
    { ...sample, ssrc: 101 },
    { ...sample, totalDecodeTime: 2 },
    { ...sample, framesDecoded: 61 },
    { ...sample, framesDecoded: undefined },
  ]) {
    assert.equal(receiverStats(prev, next).decode, undefined);
  }
  assert.equal(receiverStats(sample, { ...sample, framesDecoded: 51 }).decode, 0);
});

test("RTP assembly and decoder processing have different denominators", () => {
  const a = {
    ...sample,
    totalAssemblyTime: 2,
    framesAssembledFromMultiplePackets: 19,
    totalProcessingDelay: 10,
  };
  const b = {
    ...a,
    totalAssemblyTime: 2.125,
    framesAssembledFromMultiplePackets: 24,
    totalProcessingDelay: 10.5,
    framesDecoded: 70,
    jitter: 0.004,
  };
  const result = receiverStats(a, b);
  assert.equal(result.assembly, 25);
  assert.equal(result.processing, 25);
  assert.equal(result.jitter, 4);
  assert.equal(receiverStats(a, { ...b, codecId: "other" }).processing, undefined);
  assert.equal(
    receiverStats(a, { ...b, framesAssembledFromMultiplePackets: 19 }).assembly,
    undefined,
  );
});
