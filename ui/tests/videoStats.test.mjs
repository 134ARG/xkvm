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
