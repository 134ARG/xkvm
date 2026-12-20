// eslint-disable-next-line import/no-unresolved -- Vite loads shader source with ?raw.
import shaderSource from "./cas.wgsl?raw";
import type { CasRenderer } from "./cas";

// One asynchronous sample in flight, only while the statistics panel is open.
function createTimer(device: GPUDevice) {
  const querySet = device.createQuerySet({ type: "timestamp", count: 2 });
  const resolve = device.createBuffer({
    size: 16,
    usage: GPUBufferUsage.QUERY_RESOLVE | GPUBufferUsage.COPY_SRC,
  });
  const read = device.createBuffer({
    size: 16,
    usage: GPUBufferUsage.COPY_DST | GPUBufferUsage.MAP_READ,
  });
  let frame = 0;
  let result: number | undefined;
  return {
    sample() {
      if (frame++ % 6 !== 0 || read.mapState !== "unmapped") return;
      return { querySet, beginningOfPassWriteIndex: 0, endOfPassWriteIndex: 1 };
    },
    resolve(encoder: GPUCommandEncoder) {
      encoder.resolveQuerySet(querySet, 0, 2, resolve, 0);
      encoder.copyBufferToBuffer(resolve, 0, read, 0, 16);
    },
    collect() {
      void read
        .mapAsync(GPUMapMode.READ)
        .then(() => {
          if (read.mapState !== "mapped") return;
          const [start, end] = new BigUint64Array(read.getMappedRange());
          read.unmap();
          if (end > start) result = Number(end - start) / 1e6;
        })
        .catch(() => {
          /* Disposed while reading. */
        });
      const ms = result;
      result = undefined;
      return ms;
    },
    dispose() {
      querySet.destroy();
      resolve.destroy();
      read.destroy();
    },
  };
}

export async function createWebGpuCas(
  canvas: HTMLCanvasElement,
  signal: AbortSignal,
  onFailure: (reason: unknown) => void,
): Promise<CasRenderer> {
  const gpu = navigator.gpu;
  const adapter = await gpu.requestAdapter({ powerPreference: "low-power" });
  if (!adapter) throw new Error("WebGPU adapter unavailable");
  signal.throwIfAborted();
  const timestamps = adapter.features.has("timestamp-query");
  const device = await adapter.requestDevice({
    requiredFeatures: timestamps ? ["timestamp-query"] : [],
  });
  let context: GPUCanvasContext | null = null;
  let timer: ReturnType<typeof createTimer> | undefined;
  const dispose = () => {
    timer?.dispose();
    context?.unconfigure();
    device.destroy();
  };

  try {
    signal.throwIfAborted();
    const format = gpu.getPreferredCanvasFormat();
    const module = device.createShaderModule({ code: shaderSource });
    const pipeline = await device.createRenderPipelineAsync({
      layout: "auto",
      vertex: { module, entryPoint: "vertex" },
      fragment: { module, entryPoint: "fragment", targets: [{ format }] },
    });
    signal.throwIfAborted();
    context = canvas.getContext("webgpu");
    if (!context) throw new Error("WebGPU canvas unavailable");
    const target = context;

    // Validation errors generally don't throw. Check the initial submission
    // before covering the video, then listen for asynchronous failures.
    device.addEventListener("uncapturederror", event => onFailure(event.error), { signal });
    void device.lost.then(onFailure);
    device.pushErrorScope("validation");
    target.configure({ device, format, alphaMode: "opaque" });
    const layout = pipeline.getBindGroupLayout(0);
    const sampler = device.createSampler();
    const buffer = device.createBuffer({
      size: 32,
      usage: GPUBufferUsage.UNIFORM | GPUBufferUsage.COPY_DST,
    });
    let previous: Float32Array | undefined;
    let wrapVideo = false;

    return {
      maxSize: device.limits.maxTextureDimension2D,
      gpuTimer: timestamps,
      async checkFirstFrame() {
        const error = await device.popErrorScope();
        if (error) throw error;
        await device.queue.onSubmittedWorkDone();
      },
      draw(video, params, newFrame, measure) {
        if (measure && timestamps) timer ??= createTimer(device);
        if (newFrame && !measure && timer) {
          timer.dispose();
          timer = undefined;
        }
        const timestampWrites = measure ? timer?.sample() : undefined;
        if (params !== previous) {
          device.queue.writeBuffer(buffer, 0, params);
          previous = params;
        }

        // An external texture from <video> expires after this task. Re-import
        // even for a settings-only repaint. Some WebViews need a VideoFrame.
        let frame: VideoFrame | undefined;
        try {
          let texture: GPUExternalTexture | undefined;
          if (!wrapVideo) {
            try {
              texture = device.importExternalTexture({ source: video });
            } catch (error) {
              if (typeof VideoFrame !== "function") throw error;
              wrapVideo = true;
            }
          }
          if (!texture) {
            frame = new VideoFrame(video);
            texture = device.importExternalTexture({ source: frame });
          }
          const group = device.createBindGroup({
            layout,
            entries: [
              { binding: 0, resource: { buffer } },
              { binding: 1, resource: sampler },
              { binding: 2, resource: texture },
            ],
          });
          const encoder = device.createCommandEncoder();
          const pass = encoder.beginRenderPass({
            colorAttachments: [
              { view: target.getCurrentTexture().createView(), loadOp: "clear", storeOp: "store" },
            ],
            timestampWrites,
          });
          pass.setPipeline(pipeline);
          pass.setBindGroup(0, group);
          pass.draw(3);
          pass.end();
          if (timestampWrites) timer?.resolve(encoder);
          device.queue.submit([encoder.finish()]);
          if (timestampWrites) return timer?.collect();
        } finally {
          frame?.close();
        }
      },
      dispose,
    };
  } catch (error) {
    dispose();
    throw error;
  }
}
