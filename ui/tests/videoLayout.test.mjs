import assert from "node:assert/strict";
import test from "node:test";
import { videoFrameSize } from "../src/video/layout.ts";

test("actual size uses device pixels, fits undersized windows, and never crops", () => {
  const frame = (w, h, dpr, mode = "actual") => videoFrameSize(w, h, 1920, 1080, mode, dpr);
  assert.deepEqual(frame(1600, 1000, 2), { width: 960, height: 540 });
  assert.deepEqual(frame(1600, 1000, 1.5), { width: 1280, height: 720 });
  assert.deepEqual(frame(1600, 1000, 2, "fit"), { width: 1600, height: 900 });
  assert.deepEqual(frame(640, 1000, 2), { width: 640, height: 360 });
  assert.deepEqual(frame(1600, 450, 2), { width: 800, height: 450 });
  assert.deepEqual(videoFrameSize(1200, 600, 0, 0, "actual", 2), { width: 800, height: 600 });
});
