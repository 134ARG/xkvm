import assert from "node:assert/strict";
import test from "node:test";
import { FrameWindow, frameWindows, watchFrames } from "../src/video/timing.ts";
import { casParams, computeCanvasSize, gpuTimer, scheduleCas } from "../src/video/cas.ts";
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

test("CAS uses a single cancellable callback and draws once per video frame", () => {
  let callback,
    id = 0,
    cancelled,
    draws = 0;
  const cancel = scheduleCas(
    {
      requestVideoFrameCallback(fn) {
        callback = fn;
        return ++id;
      },
      cancelVideoFrameCallback(n) {
        cancelled = n;
      },
    },
    () => draws++,
  );
  assert.equal(draws, 0);
  callback();
  callback();
  assert.equal(draws, 2);
  cancel();
  callback();
  assert.equal(cancelled, 3);
  assert.equal(draws, 2);
});

test("fallback skips repeated display ticks; diagnostics stop on unmount", () => {
  let next,
    interval,
    cleared,
    cancelled,
    draws = 0,
    total = 1,
    frameCallback;
  const video = {
    getVideoPlaybackQuality: () => ({ totalVideoFrames: total, droppedVideoFrames: 0 }),
  };
  const overrides = {
    requestAnimationFrame(cb) {
      next = cb;
      return 3;
    },
    cancelAnimationFrame(id) {
      cancelled = id;
    },
    window: {
      setInterval(cb) {
        interval = cb;
        return 22;
      },
    },
    clearInterval(id) {
      cleared = id;
    },
    document: new EventTarget(),
  };
  const originals = Object.fromEntries(Object.keys(overrides).map(k => [k, globalThis[k]]));
  try {
    Object.assign(globalThis, overrides);
    const cancel = scheduleCas(video, () => draws++);
    next();
    next();
    total++;
    next();
    cancel();
    next();
    assert.equal(draws, 2);
    assert.equal(cancelled, 3);
    video.requestVideoFrameCallback = fn => {
      frameCallback = fn;
      return 11;
    };
    video.cancelVideoFrameCallback = id => assert.equal(id, 11);
    let samples;
    const stop = watchFrames(video, s => {
      samples = s;
    });
    assert.equal(frameWindows.has(video), true);
    next();
    frameCallback(1, { presentedFrames: 1, presentationTime: 1, expectedDisplayTime: 4 });
    interval();
    assert.equal(samples.submitToDisplay.mean, 3);
    document.dispatchEvent(new Event("visibilitychange"));
    assert.equal(samples, undefined);
    stop();
    assert.equal(cleared, 22);
    assert.equal(frameWindows.has(video), false);
  } finally {
    Object.assign(globalThis, originals);
  }
});

test("GPU queries never block for results, discard disjoint samples and clean up", () => {
  let ready = false,
    disjoint = false,
    deleted = 0,
    reads = 0;
  const ext = {
    TIME_ELAPSED_EXT: 1,
    QUERY_RESULT_AVAILABLE_EXT: 2,
    QUERY_RESULT_EXT: 3,
    getQueryEXT: () => 32,
    createQueryEXT: () => ({}),
    beginQueryEXT() {},
    endQueryEXT() {},
    deleteQueryEXT() {
      deleted++;
    },
    getQueryObjectEXT(_, key) {
      if (key === 2) return ready;
      reads++;
      return 1_500_000;
    },
  };
  const timer = gpuTimer({ getExtension: () => ext, getParameter: () => disjoint });
  const tick = () => {
    const ms = timer.begin();
    timer.end();
    return ms;
  };
  for (let i = 0; i < 12; i++) assert.equal(tick(), undefined);
  assert.equal(reads, 0);
  ready = true;
  assert.equal(tick(), 1.5);
  disjoint = true;
  for (let i = 0; i < 6; i++) assert.equal(tick(), undefined);
  assert.equal(reads, 1);
  timer.dispose();
  assert.equal(deleted, 3);
  assert.equal(gpuTimer({ getExtension: () => null }), undefined);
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
