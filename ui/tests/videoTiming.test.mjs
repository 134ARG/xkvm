import assert from "node:assert/strict";
import test from "node:test";
import { FrameWindow, frameWindows, watchFrames } from "../src/video/timing.ts";
import { initWebGpuFsr } from "../src/video/webgpuFsr.ts";
import {
  computeCanvasSize,
  easuCon0,
  gpuTimer,
  rcasStep,
  scheduleCas,
  selectFsrMode,
} from "../src/video/cas.ts";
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

test("FSR 1.0 selects 1-pass RCAS at 1:1/downscale/rounding and 2-pass EASU+RCAS on real upscales", () => {
  assert.equal(selectFsrMode(1920, 1080, 1920, 1080), "rcas");
  // Minor CSS/DPR rounding within 5% stays on single-pass 5-tap RCAS without an intermediate FBO
  assert.equal(selectFsrMode(1920, 1080, 1960, 1102), "rcas");
  // Downscaling uses hardware bilinear + single-pass RCAS at output-pixel spacing
  assert.equal(selectFsrMode(3840, 2160, 1920, 1080), "rcas");
  // Real upscaling (e.g. 1080p -> 1440p or 4K/Retina DPR=2) enables 2-pass EASU + RCAS
  assert.equal(selectFsrMode(1920, 1080, 2560, 1440), "easu-rcas");
  assert.equal(selectFsrMode(1920, 1080, 3840, 2160), "easu-rcas");
  assert.equal(selectFsrMode(0, 0, 1920, 1080), "rcas");
});

test("FSR 1.0 EASU constants, RCAS tap steps and canvas size clamping preserve aspect and centers", () => {
  // At 2x upscale (1920x1080 -> 3840x2160), output pixel 0 maps to source position -0.25
  const [sx, sy, bx, by] = easuCon0(1920, 1080, 3840, 2160);
  assert.equal(sx, 0.5);
  assert.equal(sy, 0.5);
  assert.equal(bx, -0.25);
  assert.equal(by, -0.25);

  // 2-pass RCAS steps by 1 FBO texel (output size)
  assert.deepEqual(rcasStep("easu-rcas", 1920, 1080, 3840, 2160), [1 / 3840, 1 / 2160]);
  // 1-pass RCAS within 5% deadband steps by 1 source texel
  assert.deepEqual(rcasStep("rcas", 1920, 1080, 1960, 1102), [1 / 1920, 1 / 1080]);
  // 1-pass RCAS when downscaling steps by 1 output pixel so bilinear taps do not self-overlap
  assert.deepEqual(rcasStep("rcas", 3840, 2160, 1920, 1080), [1 / 1920, 1 / 1080]);

  assert.deepEqual(computeCanvasSize(1920, 1080, 2, 8192), { width: 3840, height: 2160 });
  // Preserves 16:9 aspect ratio when clamped by GPU MAX_TEXTURE_SIZE
  assert.deepEqual(computeCanvasSize(3840, 2160, 2, 4096), { width: 4096, height: 2304 });
});

test("WebGPU FSR leaves canvas untouched on failed probe and runs 1-pass/2-pass zero-copy passes", async () => {
  const originalNavigator = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const originalWindow = globalThis.window;
  const originalMedia = globalThis.HTMLMediaElement;
  const originalVideoFrame = globalThis.VideoFrame;

  try {
    globalThis.HTMLMediaElement = { HAVE_CURRENT_DATA: 2 };
    globalThis.window = { devicePixelRatio: 1 };

    // 1. Validation failure must not touch canvas.getContext("webgpu"), preserving WebGL fallback.
    let getContextCalls = 0;
    Object.defineProperty(globalThis, "navigator", {
      configurable: true,
      value: {
        gpu: {
          getPreferredCanvasFormat: () => "bgra8unorm",
          requestAdapter: async () => ({
            features: { has: () => false },
            requestDevice: async () => ({
              lost: new Promise(() => {}),
              queue: { writeBuffer() {}, submit() {} },
              createShaderModule: () => ({
                getCompilationInfo: async () => ({
                  messages: [{ type: "error", message: "synthetic compile error" }],
                }),
              }),
              pushErrorScope() {},
              popErrorScope: async () => null,
              destroy() {},
            }),
          }),
        },
      },
    });

    const untouchedCanvas = {
      hidden: false,
      width: 300,
      height: 150,
      getContext() {
        getContextCalls++;
        return null;
      },
    };
    const failed = await initWebGpuFsr(
      {
        canvas: untouchedCanvas,
        video: { readyState: 4, videoWidth: 1920, videoHeight: 1080 },
        getSize: () => ({ width: 1920, height: 1080 }),
        getSettings: () => ({ sharpness: 0.5, saturation: 1, brightness: 1, contrast: 1 }),
        onReady() {},
        onUnavailable() {},
        onDeviceLost() {},
      },
      () => false,
    );
    assert.equal(failed, null);
    assert.equal(getContextCalls, 0);

    // 2. Working WebGPU device runs 1-pass RCAS at 1:1, 2-pass EASU+RCAS on upscale,
    // falls back to VideoFrame wrapper if direct video import throws, and handles device.lost.
    let frameCb = null;
    let passes = [];
    let closedFrames = 0;
    let throwDirectImport = false;
    let resolveLost;
    const lostPromise = new Promise(resolve => {
      resolveLost = resolve;
    });

    globalThis.VideoFrame = class {
      close() {
        closedFrames++;
      }
    };

    Object.defineProperty(globalThis, "navigator", {
      configurable: true,
      value: {
        gpu: {
          getPreferredCanvasFormat: () => "bgra8unorm",
          requestAdapter: async () => ({
            features: { has: () => false },
            requestDevice: async () => ({
              limits: { maxTextureDimension2D: 8192 },
              lost: lostPromise,
              queue: { writeBuffer() {}, submit() {} },
              createShaderModule: () => ({
                getCompilationInfo: async () => ({ messages: [] }),
              }),
              createRenderPipeline: desc => ({
                entry: desc.fragment.entryPoint,
                getBindGroupLayout: () => ({}),
              }),
              createBuffer: () => ({ destroy() {} }),
              createSampler: () => ({}),
              createTexture: () => ({ createView: () => ({}), destroy() {} }),
              createBindGroup: () => ({}),
              importExternalTexture: ({ source }) => {
                if (throwDirectImport && !(source instanceof globalThis.VideoFrame)) {
                  throw new Error("MediaStream needs VideoFrame");
                }
                return {};
              },
              createCommandEncoder: () => ({
                beginRenderPass: () => {
                  const record = {};
                  passes.push(record);
                  return {
                    setPipeline(p) {
                      record.entry = p.entry;
                    },
                    setBindGroup() {},
                    draw(n) {
                      record.vertices = n;
                    },
                    end() {},
                  };
                },
                finish: () => ({}),
              }),
              pushErrorScope() {},
              popErrorScope: async () => null,
              destroy() {},
            }),
          }),
        },
      },
    });

    let size = { width: 1920, height: 1080 };
    let readyCount = 0;
    let lostCount = 0;
    const video = {
      readyState: 4,
      videoWidth: 1920,
      videoHeight: 1080,
      requestVideoFrameCallback(cb) {
        frameCb = cb;
        return 1;
      },
      cancelVideoFrameCallback() {},
    };
    const canvas = {
      hidden: false,
      width: 300,
      height: 150,
      getContext(type) {
        assert.equal(type, "webgpu");
        return {
          configure() {},
          unconfigure() {},
          getCurrentTexture: () => ({ createView: () => ({}) }),
        };
      },
    };

    const handle = await initWebGpuFsr(
      {
        canvas,
        video,
        getSize: () => size,
        getSettings: () => ({ sharpness: 0.5, saturation: 1, brightness: 1, contrast: 1 }),
        onReady() {
          readyCount++;
        },
        onUnavailable() {},
        onDeviceLost() {
          lostCount++;
        },
      },
      () => false,
    );
    assert.notEqual(handle, null);

    // 1:1 -> 1-pass zero-copy fsRcasExternal
    passes = [];
    frameCb();
    assert.equal(readyCount, 1);
    assert.equal(canvas.hidden, false);
    assert.deepEqual(passes, [{ entry: "fsRcasExternal", vertices: 3 }]);

    // 2x upscale + older WebKit VideoFrame wrapper fallback -> 2-pass fsEasuExternal + fsRcasIntermediate
    size = { width: 3840, height: 2160 };
    throwDirectImport = true;
    passes = [];
    handle.repaint();
    assert.equal(closedFrames, 1);
    assert.deepEqual(passes, [
      { entry: "fsEasuExternal", vertices: 3 },
      { entry: "fsRcasIntermediate", vertices: 3 },
    ]);

    // Runtime device loss triggers WebGL fallback callback
    resolveLost({ reason: "unknown" });
    await Promise.resolve();
    assert.equal(lostCount, 1);
    handle.dispose();
  } finally {
    if (originalNavigator) Object.defineProperty(globalThis, "navigator", originalNavigator);
    else delete globalThis.navigator;
    globalThis.window = originalWindow;
    globalThis.HTMLMediaElement = originalMedia;
    globalThis.VideoFrame = originalVideoFrame;
  }
});
