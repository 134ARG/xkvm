import assert from "node:assert/strict";
import test from "node:test";
import { FrameWindow } from "../src/video/timing.ts";
import { casParams, computeCanvasSize } from "../src/video/cas.ts";
import { applyBufferTarget } from "../src/video/buffer.ts";

test("0 ms is an opt-in hint and disabling it restores null", () => {
  const receiver = { jitterBufferTarget: null };
  assert.equal(applyBufferTarget(receiver, true), "requested");
  assert.equal(receiver.jitterBufferTarget, 0);
  assert.equal(applyBufferTarget(receiver, false), "auto");
  assert.equal(receiver.jitterBufferTarget, null);
  const missing = {};
  assert.equal(applyBufferTarget(missing, true), "unsupported");
  assert.deepEqual(missing, {});
  assert.equal(applyBufferTarget(Object.freeze(receiver), true), "rejected");
  assert.equal(
    applyBufferTarget(
      {
        get jitterBufferTarget() {
          return null;
        },
        set jitterBufferTarget(_) {},
      },
      true,
    ),
    "rejected",
  );
});

test("frame statistics use ms, per-frame deltas and actual elapsed time", () => {
  const samples = new FrameWindow();
  const frame = {
    receiveTime: 40,
    presentationTime: 50,
    expectedDisplayTime: 62,
    processingDuration: 0.003,
    presentedFrames: 110,
  };
  samples.video(frame);
  samples.video({
    ...frame,
    receiveTime: 57,
    presentationTime: 69,
    expectedDisplayTime: 80,
    presentedFrames: 111,
  });
  samples.paints = 6;
  samples.draw(0.5);
  samples.draw(1, 2.5, "WebGPU");
  const stats = samples.flush(0.1, true);
  assert.equal(stats.fps, 20);
  assert.equal(stats.rafHz, 60);
  assert.deepEqual(stats.arrival, { mean: 17, p95: 17 });
  assert.equal(stats.processing.mean, 3);
  assert.equal(stats.receiveToSubmit.mean, 11);
  assert.equal(stats.submitToDisplay.mean, 11.5);
  assert.equal(stats.receiveToDisplay.mean, 22.5);
  assert.equal(stats.casBackend, "WebGPU");
  assert.equal(stats.casFps, 20);
  assert.equal(stats.casCpu.mean, 0.75);
  assert.equal(stats.casGpu.mean, 2.5);
  samples.video({
    ...frame,
    receiveTime: 91,
    presentationTime: 99,
    expectedDisplayTime: 101,
    presentedFrames: 113,
  });
  const next = samples.flush(0.1, true);
  assert.equal(next.fps, 20);
  assert.equal(next.arrival, undefined); // skipped callbacks are not network jitter
  assert.equal(next.casBackend, undefined);
  assert.equal(next.casGpu, undefined);
  assert.equal(samples.flush(1, false).fps, undefined);
});

test("missing, negative or invalid timing is not counted as zero", () => {
  const samples = new FrameWindow();
  samples.video({ presentationTime: 8, expectedDisplayTime: 7, presentedFrames: 1 });
  samples.video({
    presentationTime: 9,
    expectedDisplayTime: 9,
    presentedFrames: 2,
    receiveTime: NaN,
  });
  const stats = samples.flush(1, true);
  assert.equal(stats.submitToDisplay.mean, 0);
  assert.equal(stats.processing, undefined);
  assert.equal(stats.receiveToDisplay, undefined);
  assert.equal(stats.receiveToSubmit, undefined);
});

test("CAS uses physical output pixels for the exact 1:1 path, not a CSS rounding threshold", () => {
  const video = { videoWidth: 1920, videoHeight: 1080 };
  const settings = {
    width: 960,
    height: 540,
    sharpness: 0.5,
    saturation: 0.75,
    brightness: 1,
    contrast: 1.5,
  };
  const params = (w, h, dpr) =>
    casParams(video, computeCanvasSize(video, { width: w, height: h }, dpr, 8192), settings);
  assert.deepEqual(
    params(960, 540, 2),
    new Float32Array([1 / 1920, 1 / 1080, 1, 1, -1 / 6.5, 0.75, 1, 1.5]),
  );
  assert.notEqual(params(1921, 1080, 1)[2], 1);
  assert.deepEqual([...params(960, 540, 1).slice(2, 4)], [2, 2]);
  assert.deepEqual([...params(1920, 1080, 2).slice(2, 4)], [0.5, 0.5]);
  assert.deepEqual(computeCanvasSize(video, { width: 3840, height: 2160 }, 2, 4096), {
    width: 4096,
    height: 2304,
  });
});
