export type FsrMode = "rcas" | "easu-rcas";

// Allow minor CSS/DPR rounding (~5%) to stay on the single-pass 5-tap RCAS path
// instead of allocating an intermediate FBO for a 1-2 px size difference.
export const EASU_UPSCALE_THRESHOLD = 1.05;

export function selectFsrMode(
  inputWidth: number,
  inputHeight: number,
  outputWidth: number,
  outputHeight: number,
): FsrMode {
  if (
    inputWidth > 0 &&
    inputHeight > 0 &&
    (outputWidth > inputWidth * EASU_UPSCALE_THRESHOLD ||
      outputHeight > inputHeight * EASU_UPSCALE_THRESHOLD)
  ) {
    return "easu-rcas";
  }
  return "rcas";
}

export function computeCanvasSize(
  cssWidth: number,
  cssHeight: number,
  dpr: number,
  maxTextureSize: number,
): { width: number; height: number } {
  const safeDpr = Number.isFinite(dpr) && dpr > 0 ? dpr : 1;
  const limit = Number.isFinite(maxTextureSize) && maxTextureSize > 0 ? maxTextureSize : 4096;
  let width = Math.max(1, Math.round(cssWidth * safeDpr));
  let height = Math.max(1, Math.round(cssHeight * safeDpr));
  if (width > limit || height > limit) {
    const ratio = Math.min(limit / width, limit / height);
    width = Math.max(1, Math.floor(width * ratio));
    height = Math.max(1, Math.floor(height * ratio));
  }
  return { width, height };
}

// Port of FsrEasuCon con0: maps output pixel centers into input texel space.
export function easuCon0(
  inputWidth: number,
  inputHeight: number,
  outputWidth: number,
  outputHeight: number,
): [number, number, number, number] {
  const scaleX = inputWidth / outputWidth;
  const scaleY = inputHeight / outputHeight;
  return [scaleX, scaleY, 0.5 * scaleX - 0.5, 0.5 * scaleY - 0.5];
}

// In 2-pass mode RCAS samples the output-sized EASU FBO; in 1-pass mode it samples
// the video texture directly at source-texel spacing (1:1) or output-pixel spacing (downscale).
export function rcasStep(
  mode: FsrMode,
  inputWidth: number,
  inputHeight: number,
  outputWidth: number,
  outputHeight: number,
): [number, number] {
  if (mode === "easu-rcas") {
    return [1 / outputWidth, 1 / outputHeight];
  }
  return [1 / Math.min(inputWidth, outputWidth), 1 / Math.min(inputHeight, outputHeight)];
}

// Only one outstanding callback. Older WebViews fall back to display ticks;
// when playback quality counters are available, skip duplicate uploads.
export function scheduleCas(video: HTMLVideoElement, draw: () => void) {
  let id = 0;
  let stopped = false;
  if (typeof video.requestVideoFrameCallback === "function") {
    const render = () => {
      if (stopped) return;
      id = video.requestVideoFrameCallback(render);
      draw();
    };
    id = video.requestVideoFrameCallback(render);
    return () => {
      stopped = true;
      video.cancelVideoFrameCallback(id);
    };
  }

  let last = -1;
  const render = () => {
    if (stopped) return;
    id = requestAnimationFrame(render);
    const quality = video.getVideoPlaybackQuality?.();
    if (quality && quality.totalVideoFrames > 0) {
      const presented = quality.totalVideoFrames - quality.droppedVideoFrames;
      if (presented === last) return;
      last = presented;
    }
    draw();
  };
  render();
  return () => {
    stopped = true;
    cancelAnimationFrame(id);
  };
}

// WebGL 1 extension, not included in lib.dom.d.ts. Never wait for the GPU.
// Limit measurements to one in flight and sample only while diagnosing CAS.
interface TimerExtension {
  TIME_ELAPSED_EXT: number;
  QUERY_COUNTER_BITS_EXT: number;
  getQueryEXT(target: number, key: number): number;
  GPU_DISJOINT_EXT: number;
  QUERY_RESULT_AVAILABLE_EXT: number;
  QUERY_RESULT_EXT: number;
  createQueryEXT(): object | null;
  deleteQueryEXT(query: object): void;
  beginQueryEXT(target: number, query: object): void;
  endQueryEXT(target: number): void;
  getQueryObjectEXT(query: object, key: number): number | boolean;
}

export function gpuTimer(gl: WebGLRenderingContext) {
  const ext = gl.getExtension("EXT_disjoint_timer_query") as TimerExtension | null;
  if (!ext || !ext.getQueryEXT(ext.TIME_ELAPSED_EXT, ext.QUERY_COUNTER_BITS_EXT)) return;
  let pending: object | null = null;
  let running = false;
  let frame = 0;
  function dispose() {
    if (pending) ext?.deleteQueryEXT(pending);
    pending = null;
  }
  return {
    begin() {
      if (frame++ % 6 !== 0) return;
      let result: number | undefined;
      if (pending) {
        const ready = ext.getQueryObjectEXT(pending, ext.QUERY_RESULT_AVAILABLE_EXT);
        if (gl.getParameter(ext.GPU_DISJOINT_EXT)) dispose();
        else if (!ready) return;
        else {
          result = Number(ext.getQueryObjectEXT(pending, ext.QUERY_RESULT_EXT)) / 1e6;
          dispose();
        }
      }
      pending = ext.createQueryEXT();
      if (pending) {
        ext.beginQueryEXT(ext.TIME_ELAPSED_EXT, pending);
        running = true;
      }
      return result;
    },
    end() {
      if (running) ext.endQueryEXT(ext.TIME_ELAPSED_EXT);
      running = false;
    },
    dispose,
  };
}
