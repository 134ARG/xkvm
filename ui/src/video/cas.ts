export interface CasSettings {
  // Omit the display target to sharpen the decoded frame at source size.
  readonly displaySize?: { width: number; height: number };
  readonly sharpness: number;
  readonly saturation: number;
  readonly brightness: number;
  readonly contrast: number;
}

export interface CasRenderer {
  readonly maxSize: number;
  readonly gpuTimer: boolean | undefined;
  // A repaint has no diagnostics sample and can reuse the current WebGL texture.
  draw(
    video: HTMLVideoElement,
    params: Float32Array<ArrayBuffer>,
    newFrame: boolean,
    measure: boolean,
  ): number | undefined;
  checkFirstFrame?(): Promise<void>;
  dispose(): void;
}

// Shared shader layout: inverse source size, scale, CAS peak and color grading.
// A scale of exactly (1, 1) selects the five-texel kernel in both shaders.
export function casParams(
  video: Pick<HTMLVideoElement, "videoWidth" | "videoHeight">,
  output: Pick<HTMLCanvasElement, "width" | "height">,
  settings: CasSettings,
) {
  const { videoWidth: w, videoHeight: h } = video;
  const sharpness = Math.min(1, Math.max(0, settings.sharpness));
  return new Float32Array([
    1 / w,
    1 / h,
    w / output.width,
    h / output.height,
    -1 / (8 - 3 * sharpness),
    settings.saturation,
    settings.brightness,
    settings.contrast,
  ]);
}

export function computeCanvasSize(
  video: Pick<HTMLVideoElement, "videoWidth" | "videoHeight">,
  display: CasSettings["displaySize"],
  dpr: number,
  maxTextureSize: number,
): { width: number; height: number } {
  const safeDpr = Number.isFinite(dpr) && dpr > 0 ? dpr : 1;
  const limit = Number.isFinite(maxTextureSize) && maxTextureSize > 0 ? maxTextureSize : 4096;
  let width = Math.max(1, display ? Math.round(display.width * safeDpr) : video.videoWidth);
  let height = Math.max(1, display ? Math.round(display.height * safeDpr) : video.videoHeight);
  if (width > limit || height > limit) {
    const ratio = Math.min(limit / width, limit / height);
    width = Math.max(1, Math.floor(width * ratio));
    height = Math.max(1, Math.floor(height * ratio));
  }
  return { width, height };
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
