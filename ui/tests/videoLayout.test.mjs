import assert from "node:assert/strict";
import test from "node:test";
import { videoFrameSize } from "../src/video/layout.ts";
import { computeCanvasSize } from "../src/video/cas.ts";

test("the video and input surface fit the window regardless of CAS resolution", () => {
  const frame = (w, h) => videoFrameSize(w, h, 1920, 1080);
  assert.deepEqual(frame(1600, 1000), { width: 1600, height: 900 });
  assert.deepEqual(frame(2560, 1600), { width: 2560, height: 1440 });
  assert.deepEqual(frame(640, 1000), { width: 640, height: 360 });
  assert.deepEqual(frame(1600, 450), { width: 800, height: 450 });
  assert.deepEqual(videoFrameSize(1200, 600, 0, 0), { width: 800, height: 600 });
});

test("source-size CAS follows the stream, not the CSS box or Retina scale", () => {
  const video = { videoWidth: 1920, videoHeight: 1080 };
  const box = videoFrameSize(1920, 1200, 1920, 1080);
  for (const dpr of [1, 1.5, 2])
    assert.deepEqual(computeCanvasSize(video, undefined, dpr, 8192), { width: 1920, height: 1080 });
  assert.deepEqual(computeCanvasSize(video, box, 2, 8192), { width: 3840, height: 2160 });
  video.videoWidth = 1280;
  video.videoHeight = 720;
  assert.deepEqual(computeCanvasSize(video, undefined, 2, 8192), { width: 1280, height: 720 });
  assert.deepEqual(computeCanvasSize(video, undefined, 2, 1024), { width: 1024, height: 576 });
});
