// Per-video diagnostics live only while the connection panel is open. No
// React/store updates on the render path; publish one snapshot per second.
export interface Timing {
  mean: number;
  p95: number;
}

export type CasBackend = "WebGPU" | "WebGL";

export type CasFallback = "unavailable" | "init" | "runtime";
export interface CasStatus {
  backend: CasBackend;
  fallback?: CasFallback;
  gpuTimer?: boolean;
}

// Keep capability diagnostics visible even when there are no new video frames.
export const casStatus = new WeakMap<HTMLVideoElement, CasStatus>();

export interface FrameStats {
  casStatus?: CasStatus;
  fps?: number;
  rafHz: number;
  arrival?: Timing;
  receiveToSubmit?: Timing;
  submitToDisplay?: Timing;
  receiveToDisplay?: Timing;
  processing?: Timing;
  casBackend?: CasBackend;
  casFps?: number;
  casCpu?: Timing;
  casGpu?: Timing;
}

export function summarize(values: number[]): Timing | undefined {
  if (!values.length) return;
  values.sort((a, b) => a - b);
  return {
    mean: values.reduce((sum, v) => sum + v, 0) / values.length,
    p95: values[Math.ceil(values.length * 0.95) - 1],
  };
}

function record(values: number[], ms: number) {
  if (Number.isFinite(ms) && ms >= 0) values.push(ms);
}

export class FrameWindow {
  private previous?: VideoFrameCallbackMetadata;
  private frames = 0;
  private arrival: number[] = [];
  private receiveToSubmit: number[] = [];
  private submitToDisplay: number[] = [];
  private receiveToDisplay: number[] = [];
  private processing: number[] = [];
  private cpu: number[] = [];
  private gpu: number[] = [];
  private backend?: CasBackend;
  paints = 0;

  video(frame: VideoFrameCallbackMetadata) {
    const previous = this.previous;
    this.previous = frame;
    const count = previous ? frame.presentedFrames - previous.presentedFrames : 1;
    this.frames += count > 0 ? count : 0;
    const { receiveTime, presentationTime, expectedDisplayTime, processingDuration } = frame;
    if (receiveTime != null) {
      if (count === 1 && previous?.receiveTime != null) {
        record(this.arrival, receiveTime - previous.receiveTime);
      }
      record(this.receiveToSubmit, presentationTime - receiveTime);
      record(this.receiveToDisplay, expectedDisplayTime - receiveTime);
    }
    record(this.submitToDisplay, expectedDisplayTime - presentationTime);
    if (processingDuration != null) record(this.processing, processingDuration * 1000);
  }

  draw(cpuMs: number, gpuMs?: number, backend?: CasBackend) {
    record(this.cpu, cpuMs);
    if (gpuMs != null) record(this.gpu, gpuMs);
    if (backend) this.backend = backend;
  }

  flush(seconds: number, hasVideoCallback: boolean): FrameStats {
    const stats = {
      fps: hasVideoCallback ? this.frames / seconds : undefined,
      rafHz: this.paints / seconds,
      arrival: summarize(this.arrival),
      receiveToSubmit: summarize(this.receiveToSubmit),
      submitToDisplay: summarize(this.submitToDisplay),
      receiveToDisplay: summarize(this.receiveToDisplay),
      processing: summarize(this.processing),
      casBackend: this.cpu.length ? this.backend : undefined,
      casFps: this.cpu.length ? this.cpu.length / seconds : undefined,
      casCpu: summarize(this.cpu),
      casGpu: summarize(this.gpu),
    };
    this.paints = this.frames = 0;
    this.arrival = [];
    this.receiveToSubmit = [];
    this.submitToDisplay = [];
    this.receiveToDisplay = [];
    this.processing = [];
    this.cpu = [];
    this.gpu = [];
    this.backend = undefined;
    return stats;
  }
}

export const frameWindows = new WeakMap<HTMLVideoElement, FrameWindow>();

export function watchFrames(video: HTMLVideoElement, publish: (stats?: FrameStats) => void) {
  const hasCallback = typeof video.requestVideoFrameCallback === "function";
  let samples = new FrameWindow();
  let started = performance.now();
  let videoId = 0;
  let paintId = 0;
  let stopped = false;
  const onFrame: VideoFrameRequestCallback = (_, frame) => {
    if (stopped) return;
    samples.video(frame);
    videoId = video.requestVideoFrameCallback(onFrame);
  };
  const onPaint = () => {
    if (stopped) return;
    samples.paints++;
    paintId = requestAnimationFrame(onPaint);
  };
  function reset() {
    started = performance.now();
    samples = new FrameWindow();
    frameWindows.set(video, samples);
    publish(undefined);
  }
  reset();
  if (hasCallback) videoId = video.requestVideoFrameCallback(onFrame);
  paintId = requestAnimationFrame(onPaint);
  const interval = window.setInterval(() => {
    const now = performance.now();
    if (!document.hidden && now > started)
      publish({
        ...samples.flush((now - started) / 1000, hasCallback),
        casStatus: casStatus.get(video),
      });
    started = now;
  }, 1000);
  document.addEventListener("visibilitychange", reset);
  return () => {
    stopped = true;
    clearInterval(interval);
    document.removeEventListener("visibilitychange", reset);
    cancelAnimationFrame(paintId);
    if (hasCallback) video.cancelVideoFrameCallback(videoId);
    frameWindows.delete(video);
  };
}
