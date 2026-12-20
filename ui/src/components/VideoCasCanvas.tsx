import { useEffect, useRef, useState } from "react";

import {
  casParams,
  computeCanvasSize,
  scheduleCas,
  type CasRenderer,
  type CasSettings,
} from "@/video/cas";
import { useDevicePixelRatio } from "@/hooks/useDevicePixelRatio";
import { casStatus, frameWindows, type CasFallback, type CasStatus } from "@/video/timing";
import { createWebGlCas } from "@/video/webglCas";
import { createWebGpuCas } from "@/video/webgpuCas";

interface VideoCasCanvasProps extends CasSettings {
  readonly video: HTMLVideoElement;
  readonly onReady: () => void;
  readonly onUnavailable: () => void;
}

export default function VideoCasCanvas({
  video,
  displaySize,
  sharpness,
  saturation,
  brightness,
  contrast,
  onReady,
  onUnavailable,
}: VideoCasCanvasProps) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const dpr = useDevicePixelRatio();
  const displayDpr = displaySize ? dpr : 1;
  const settings = useRef({ displaySize, displayDpr, sharpness, saturation, brightness, contrast });
  const repaint = useRef<(() => void) | null>(null);
  const [fallback, setFallback] = useState<CasFallback | undefined>(() =>
    navigator.gpu ? undefined : "unavailable",
  );
  const backend = fallback ? "WebGL" : "WebGPU";
  const [generation, setGeneration] = useState(0);

  useEffect(() => {
    settings.current = { displaySize, displayDpr, sharpness, saturation, brightness, contrast };
    repaint.current?.();
  }, [displaySize, displayDpr, sharpness, saturation, brightness, contrast]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;

    const controller = new AbortController();
    const { signal } = controller;
    let renderer: CasRenderer | undefined;
    let cancel: (() => void) | undefined;
    const status: CasStatus = { backend, fallback };
    let ready = false;
    const stop = () => {
      if (signal.aborted) return;
      controller.abort();
      casStatus.delete(video);
      cancel?.();
      repaint.current = null;
      canvas.hidden = true;
      if (ready) onUnavailable();
      renderer?.dispose();
    };
    const fail = (error: unknown) => {
      if (signal.aborted) return;
      console.warn(`CAS ${backend} unavailable`, error);
      stop();
      // A canvas that acquired a WebGPU context cannot switch to WebGL.
      if (backend === "WebGPU") setFallback(ready ? "runtime" : "init");
    };
    const show = () => {
      if (signal.aborted) return;
      ready = true;
      casStatus.set(video, status);
      canvas.hidden = false;
      onReady();
    };
    const restored = () => setGeneration(value => value + 1);
    if (backend === "WebGL") {
      canvas.addEventListener(
        "webglcontextlost",
        event => {
          event.preventDefault();
          stop();
        },
        { signal },
      );
      canvas.addEventListener("webglcontextrestored", restored);
    }

    const start = async () => {
      const active =
        backend === "WebGPU" ? await createWebGpuCas(canvas, signal, fail) : createWebGlCas(canvas);
      if (signal.aborted) {
        active.dispose();
        return;
      }
      renderer = active;
      let previous: CasSettings | undefined;
      let vw = 0,
        vh = 0;
      let params: ReturnType<typeof casParams>;
      let submitted = false;

      const draw = (newFrame: boolean) => {
        if (
          signal.aborted ||
          video.readyState < HTMLMediaElement.HAVE_CURRENT_DATA ||
          !video.videoWidth ||
          !video.videoHeight
        )
          return;
        const current = settings.current;
        const samples = newFrame && ready ? frameWindows.get(video) : undefined;
        const started = samples ? performance.now() : 0;
        try {
          if (previous !== current || vw !== video.videoWidth || vh !== video.videoHeight) {
            previous = current;
            vw = video.videoWidth;
            vh = video.videoHeight;
            const size = computeCanvasSize(
              video,
              current.displaySize,
              current.displayDpr,
              active.maxSize,
            );
            if (canvas.width !== size.width) canvas.width = size.width;
            if (canvas.height !== size.height) canvas.height = size.height;
            params = casParams(video, canvas, current);
          }
          const gpuMs = active.draw(video, params, newFrame, !!samples);
          status.gpuTimer = active.gpuTimer;
          samples?.draw(performance.now() - started, gpuMs, backend);
          if (!submitted) {
            submitted = true;
            if (active.checkFirstFrame) void active.checkFirstFrame().then(show, fail);
            else show();
          }
        } catch (error) {
          fail(error);
        }
      };

      repaint.current = () => draw(false);
      video.addEventListener("resize", repaint.current, { signal });
      // A paused or static stream may already have its only frame. The RAF
      // fallback draws immediately itself, whereas rVFC waits for a new frame.
      if (typeof video.requestVideoFrameCallback === "function") draw(false);
      if (signal.aborted) return;
      cancel = scheduleCas(video, () => draw(true));
      if (signal.aborted) cancel();
    };
    void start().catch(fail);
    return () => {
      canvas.removeEventListener("webglcontextrestored", restored);
      stop();
    };
  }, [backend, fallback, generation, video, onReady, onUnavailable]);

  return (
    <canvas
      key={backend}
      ref={canvasRef}
      hidden
      className="pointer-events-none absolute inset-0 h-full w-full"
    />
  );
}
