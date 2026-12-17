import { computeCanvasSize, easuCon0, rcasStep, scheduleCas, selectFsrMode } from "./cas.ts";
import { frameWindows } from "./timing.ts";

// Minimal WebGPU type declarations (lib.dom.d.ts does not bundle @webgpu/types).
interface GPUCompilationMessageLike {
  readonly type: "error" | "warning" | "info";
  readonly message: string;
}

interface GPUCompilationInfoLike {
  readonly messages: readonly GPUCompilationMessageLike[];
}

interface GPUShaderModuleLike {
  getCompilationInfo?(): Promise<GPUCompilationInfoLike>;
}

interface GPUBufferLike {
  readonly mapState?: "unmapped" | "pending" | "mapped";
  mapAsync(mode: number): Promise<void>;
  getMappedRange(): ArrayBuffer;
  unmap(): void;
  destroy(): void;
}

interface GPUTextureViewLike {
  readonly __brand?: "GPUTextureView";
}

interface GPUTextureLike {
  createView(): GPUTextureViewLike;
  destroy(): void;
}

interface GPUQuerySetLike {
  destroy(): void;
}

interface GPUBindGroupLayoutLike {
  readonly __brand?: "GPUBindGroupLayout";
}

interface GPUBindGroupLike {
  readonly __brand?: "GPUBindGroup";
}

interface GPURenderPipelineLike {
  getBindGroupLayout(index: number): GPUBindGroupLayoutLike;
}

interface GPURenderPassEncoderLike {
  setPipeline(pipeline: GPURenderPipelineLike): void;
  setBindGroup(index: number, bindGroup: GPUBindGroupLike): void;
  draw(vertexCount: number): void;
  end(): void;
}

interface GPUCommandBufferLike {
  readonly __brand?: "GPUCommandBuffer";
}

interface GPUCommandEncoderLike {
  beginRenderPass(descriptor: {
    colorAttachments: readonly {
      view: GPUTextureViewLike;
      loadOp: "clear" | "load";
      storeOp: "store" | "discard";
      clearValue?: { r: number; g: number; b: number; a: number };
    }[];
    timestampWrites?: {
      querySet: GPUQuerySetLike;
      beginningOfPassWriteIndex: number;
      endOfPassWriteIndex: number;
    };
  }): GPURenderPassEncoderLike;
  resolveQuerySet(
    querySet: GPUQuerySetLike,
    firstQuery: number,
    queryCount: number,
    destination: GPUBufferLike,
    destinationOffset: number,
  ): void;
  copyBufferToBuffer(
    source: GPUBufferLike,
    sourceOffset: number,
    destination: GPUBufferLike,
    destinationOffset: number,
    size: number,
  ): void;
  finish(): GPUCommandBufferLike;
}

interface GPUExternalTextureLike {
  readonly __brand?: "GPUExternalTexture";
}

interface GPUSamplerLike {
  readonly __brand?: "GPUSampler";
}

interface GPUDeviceLostInfoLike {
  readonly reason?: string;
  readonly message?: string;
}

interface GPUErrorLike {
  readonly message: string;
}

interface GPUDeviceLike {
  readonly limits?: { readonly maxTextureDimension2D?: number };
  readonly lost: Promise<GPUDeviceLostInfoLike>;
  readonly queue: {
    writeBuffer(buffer: GPUBufferLike, bufferOffset: number, data: Float32Array): void;
    submit(commandBuffers: readonly GPUCommandBufferLike[]): void;
  };
  createShaderModule(descriptor: { code: string }): GPUShaderModuleLike;
  createBuffer(descriptor: { size: number; usage: number }): GPUBufferLike;
  createTexture(descriptor: {
    size: { width: number; height: number };
    format: string;
    usage: number;
  }): GPUTextureLike;
  createSampler(descriptor: {
    magFilter: "nearest" | "linear";
    minFilter: "nearest" | "linear";
  }): GPUSamplerLike;
  createRenderPipeline(descriptor: {
    layout: "auto";
    vertex: { module: GPUShaderModuleLike; entryPoint: string };
    fragment: {
      module: GPUShaderModuleLike;
      entryPoint: string;
      targets: readonly { format: string }[];
    };
    primitive: { topology: "triangle-list" };
  }): GPURenderPipelineLike;
  createBindGroup(descriptor: {
    layout: GPUBindGroupLayoutLike;
    entries: readonly {
      binding: number;
      resource:
        | { buffer: GPUBufferLike }
        | GPUSamplerLike
        | GPUExternalTextureLike
        | GPUTextureViewLike;
    }[];
  }): GPUBindGroupLike;
  createQuerySet(descriptor: { type: "timestamp"; count: number }): GPUQuerySetLike;
  createCommandEncoder(): GPUCommandEncoderLike;
  importExternalTexture(descriptor: {
    source: HTMLVideoElement | VideoFrame;
  }): GPUExternalTextureLike;
  pushErrorScope?(filter: "validation" | "out-of-memory" | "internal"): void;
  popErrorScope?(): Promise<GPUErrorLike | null>;
  destroy(): void;
}

interface GPUAdapterLike {
  readonly features: { has(name: string): boolean };
  requestDevice(descriptor?: { requiredFeatures?: readonly string[] }): Promise<GPUDeviceLike>;
}

interface GPUCanvasContextLike {
  configure(configuration: { device: GPUDeviceLike; format: string; alphaMode: "opaque" }): void;
  unconfigure(): void;
  getCurrentTexture(): GPUTextureLike;
}

interface NavigatorGPULike {
  getPreferredCanvasFormat(): string;
  requestAdapter(options?: {
    powerPreference?: "low-power" | "high-performance";
  }): Promise<GPUAdapterLike | null>;
}

const GPU_BUFFER_USAGE = {
  MAP_READ: 0x0001,
  COPY_SRC: 0x0004,
  COPY_DST: 0x0008,
  UNIFORM: 0x0040,
  QUERY_RESOLVE: 0x0200,
} as const;

const GPU_TEXTURE_USAGE = {
  TEXTURE_BINDING: 0x04,
  RENDER_ATTACHMENT: 0x10,
} as const;

const GPU_MAP_MODE_READ = 0x0001;

const sharedWgsl = `
struct Params {
  con0: vec4<f32>,
  sizes: vec4<f32>,
  grading: vec4<f32>,
  flags: vec4<f32>,
};

struct VertexOut {
  @builtin(position) position: vec4<f32>,
  @location(0) uv: vec2<f32>,
  @location(1) crossX: vec4<f32>,
  @location(2) crossY: vec4<f32>,
};

@group(0) @binding(0) var<uniform> params: Params;
@group(0) @binding(1) var texSampler: sampler;

@vertex
fn vsMain(@builtin(vertex_index) vertexIndex: u32) -> VertexOut {
  let x = f32((vertexIndex << 1u) & 2u);
  let y = f32(vertexIndex & 2u);
  let uv = vec2<f32>(x, y);
  let stepUv = params.sizes.zw;
  var vertOut: VertexOut;
  vertOut.position = vec4<f32>(x * 2.0 - 1.0, 1.0 - y * 2.0, 0.0, 1.0);
  vertOut.uv = uv;
  vertOut.crossX = vec4<f32>(uv.x - stepUv.x, uv.y, uv.x + stepUv.x, uv.y);
  vertOut.crossY = vec4<f32>(uv.x, uv.y - stepUv.y, uv.x, uv.y + stepUv.y);
  return vertOut;
}

fn fastLuma(c: vec3<f32>) -> f32 {
  return c.b * 0.5 + (c.r * 0.5 + c.g);
}

fn adjustColor(rawColor: vec3<f32>) -> vec3<f32> {
  let luma = dot(rawColor, vec3<f32>(0.2126, 0.7152, 0.0722));
  var color = mix(vec3<f32>(luma), rawColor, params.grading.y);
  color = color * params.grading.z;
  color = (color - vec3<f32>(0.5)) * params.grading.w + vec3<f32>(0.5);
  return clamp(color, vec3<f32>(0.0), vec3<f32>(1.0));
}

fn rcasResolve(b: vec3<f32>, d: vec3<f32>, e: vec3<f32>, f: vec3<f32>, h: vec3<f32>) -> vec4<f32> {
  let bL = fastLuma(b);
  let dL = fastLuma(d);
  let eL = fastLuma(e);
  let fL = fastLuma(f);
  let hL = fastLuma(h);

  var nz = 0.25 * (bL + dL + fL + hL) - eL;
  let rangeL = max(max(max(bL, dL), max(fL, hL)), eL) - min(min(min(bL, dL), min(fL, hL)), eL);
  nz = clamp(abs(nz) / max(rangeL, 0.00001), 0.0, 1.0);
  nz = 1.0 - 0.5 * nz;

  let mn4 = min(min(b, d), min(f, h));
  let mx4 = max(max(b, d), max(f, h));
  let hitMin = min(mn4, e) / max(4.0 * mx4, vec3<f32>(0.00001));
  let hitMax = (vec3<f32>(1.0) - max(mx4, e)) / min(4.0 * mn4 - vec3<f32>(4.0), vec3<f32>(-0.00001));
  let lobeRgb = max(-hitMin, hitMax);
  let maxLobe = max(lobeRgb.r, max(lobeRgb.g, lobeRgb.b));
  let rcasLimit = 0.25 - (1.0 / 16.0);
  let lobe = max(-rcasLimit, min(maxLobe, 0.0)) * params.grading.x * nz;

  var color = (lobe * (b + d + f + h) + e) / (4.0 * lobe + 1.0);
  color = clamp(color, vec3<f32>(0.0), vec3<f32>(1.0));
  if (params.flags.x > 0.5) {
    color = adjustColor(color);
  }
  return vec4<f32>(color, 1.0);
}
`;

const externalWgsl = `
${sharedWgsl}

@group(0) @binding(2) var externalTex: texture_external;

struct EasuDir {
  dir: vec2<f32>,
  edgeLen: f32,
};

fn easuQuad(w: f32, lA: f32, lB: f32, lC: f32, lD: f32, lE: f32) -> EasuDir {
  let rawLenX = max(abs(lD - lC), abs(lC - lB));
  let dirX = lD - lB;
  var lenX = clamp(abs(dirX) / max(rawLenX, 0.00001), 0.0, 1.0);
  lenX = lenX * lenX;

  let rawLenY = max(abs(lE - lC), abs(lC - lA));
  let dirY = lE - lA;
  var lenY = clamp(abs(dirY) / max(rawLenY, 0.00001), 0.0, 1.0);
  lenY = lenY * lenY;

  var res: EasuDir;
  res.dir = vec2<f32>(dirX, dirY) * w;
  res.edgeLen = (lenX + lenY) * w;
  return res;
}

fn easuWeight(off: vec2<f32>, dirVec: vec2<f32>, len2: vec2<f32>, lob: f32, clp: f32) -> f32 {
  let v = vec2<f32>(
    off.x * dirVec.x + off.y * dirVec.y,
    off.x * (-dirVec.y) + off.y * dirVec.x
  ) * len2;
  let d2 = min(dot(v, v), clp);
  var wB = 0.4 * d2 - 1.0;
  var wA = lob * d2 - 1.0;
  wB = wB * wB;
  wA = wA * wA;
  wB = 1.5625 * wB - 0.5625;
  return wB * wA;
}

@fragment
fn fsEasuExternal(vert: VertexOut) -> @location(0) vec4<f32> {
  // Port of AMD FidelityFX FSR 1.0 FsrEasuF sampling zero-copy GPUExternalTexture.
  let ip = floor(vert.position.xy);
  let ppFull = ip * params.con0.xy + params.con0.zw;
  let fp = floor(ppFull);
  let pp = ppFull - fp;

  let invIn = params.sizes.xy;
  let baseUv = (fp + vec2<f32>(0.5, 0.5)) * invIn;
  let dx = vec2<f32>(invIn.x, 0.0);
  let dy = vec2<f32>(0.0, invIn.y);

  let b = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv - dy).rgb;
  let c = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + dx - dy).rgb;
  let e = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv - dx).rgb;
  let f = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv).rgb;
  let g = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + dx).rgb;
  let h = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + 2.0 * dx).rgb;
  let i = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv - dx + dy).rgb;
  let j = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + dy).rgb;
  let k = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + dx + dy).rgb;
  let l = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + 2.0 * dx + dy).rgb;
  let n = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + 2.0 * dy).rgb;
  let o = textureSampleBaseClampToEdge(externalTex, texSampler, baseUv + dx + 2.0 * dy).rgb;

  let bL = fastLuma(b);
  let cL = fastLuma(c);
  let eL = fastLuma(e);
  let fL = fastLuma(f);
  let gL = fastLuma(g);
  let hL = fastLuma(h);
  let iL = fastLuma(i);
  let jL = fastLuma(j);
  let kL = fastLuma(k);
  let lL = fastLuma(l);
  let nL = fastLuma(n);
  let oL = fastLuma(o);

  let q0 = easuQuad((1.0 - pp.x) * (1.0 - pp.y), bL, eL, fL, gL, jL);
  let q1 = easuQuad(pp.x * (1.0 - pp.y), cL, fL, gL, hL, kL);
  let q2 = easuQuad((1.0 - pp.x) * pp.y, fL, iL, jL, kL, nL);
  let q3 = easuQuad(pp.x * pp.y, gL, jL, kL, lL, oL);

  var dirVec = q0.dir + q1.dir + q2.dir + q3.dir;
  var edgeLen = q0.edgeLen + q1.edgeLen + q2.edgeLen + q3.edgeLen;

  let dir2 = dirVec * dirVec;
  let dirR = dir2.x + dir2.y;
  if (dirR >= (1.0 / 32768.0)) {
    dirVec = dirVec * inverseSqrt(dirR);
  } else {
    dirVec = vec2<f32>(1.0, 0.0);
  }

  edgeLen = edgeLen * 0.5;
  edgeLen = edgeLen * edgeLen;

  let stretch = dot(dirVec, dirVec) / max(abs(dirVec.x), abs(dirVec.y));
  let len2 = vec2<f32>(1.0 + (stretch - 1.0) * edgeLen, 1.0 - 0.5 * edgeLen);
  let lob = 0.5 - 0.29 * edgeLen;
  let clp = 1.0 / lob;

  let min4 = min(min(f, g), min(j, k));
  let max4 = max(max(f, g), max(j, k));

  let wb = easuWeight(vec2<f32>( 0.0, -1.0) - pp, dirVec, len2, lob, clp);
  let wc = easuWeight(vec2<f32>( 1.0, -1.0) - pp, dirVec, len2, lob, clp);
  let we = easuWeight(vec2<f32>(-1.0,  0.0) - pp, dirVec, len2, lob, clp);
  let wf = easuWeight(vec2<f32>( 0.0,  0.0) - pp, dirVec, len2, lob, clp);
  let wg = easuWeight(vec2<f32>( 1.0,  0.0) - pp, dirVec, len2, lob, clp);
  let wh = easuWeight(vec2<f32>( 2.0,  0.0) - pp, dirVec, len2, lob, clp);
  let wi = easuWeight(vec2<f32>(-1.0,  1.0) - pp, dirVec, len2, lob, clp);
  let wj = easuWeight(vec2<f32>( 0.0,  1.0) - pp, dirVec, len2, lob, clp);
  let wk = easuWeight(vec2<f32>( 1.0,  1.0) - pp, dirVec, len2, lob, clp);
  let wl = easuWeight(vec2<f32>( 2.0,  1.0) - pp, dirVec, len2, lob, clp);
  let wn = easuWeight(vec2<f32>( 0.0,  2.0) - pp, dirVec, len2, lob, clp);
  let wo = easuWeight(vec2<f32>( 1.0,  2.0) - pp, dirVec, len2, lob, clp);

  let aC =
    b * wb + c * wc + e * we + f * wf + g * wg + h * wh +
    i * wi + j * wj + k * wk + l * wl + n * wn + o * wo;
  let aW = wb + wc + we + wf + wg + wh + wi + wj + wk + wl + wn + wo;

  let color = clamp(aC / max(aW, 0.00001), min4, max4);
  return vec4<f32>(color, 1.0);
}

@fragment
fn fsRcasExternal(vert: VertexOut) -> @location(0) vec4<f32> {
  let b = textureSampleBaseClampToEdge(externalTex, texSampler, vert.crossY.xy).rgb;
  let d = textureSampleBaseClampToEdge(externalTex, texSampler, vert.crossX.xy).rgb;
  let e = textureSampleBaseClampToEdge(externalTex, texSampler, vert.uv).rgb;
  let f = textureSampleBaseClampToEdge(externalTex, texSampler, vert.crossX.zw).rgb;
  let h = textureSampleBaseClampToEdge(externalTex, texSampler, vert.crossY.zw).rgb;
  return rcasResolve(b, d, e, f, h);
}
`;

const intermediateWgsl = `
${sharedWgsl}

@group(0) @binding(2) var intermediateTex: texture_2d<f32>;

@fragment
fn fsRcasIntermediate(vert: VertexOut) -> @location(0) vec4<f32> {
  let b = textureSampleLevel(intermediateTex, texSampler, vert.crossY.xy, 0.0).rgb;
  let d = textureSampleLevel(intermediateTex, texSampler, vert.crossX.xy, 0.0).rgb;
  let e = textureSampleLevel(intermediateTex, texSampler, vert.uv, 0.0).rgb;
  let f = textureSampleLevel(intermediateTex, texSampler, vert.crossX.zw, 0.0).rgb;
  let h = textureSampleLevel(intermediateTex, texSampler, vert.crossY.zw, 0.0).rgb;
  return rcasResolve(b, d, e, f, h);
}
`;

function createWebGpuTimer(device: GPUDeviceLike, enabled: boolean) {
  if (!enabled) return null;
  let querySet: GPUQuerySetLike | null = null;
  let resolveBuffer: GPUBufferLike | null = null;
  let readBuffer: GPUBufferLike | null = null;
  try {
    querySet = device.createQuerySet({ type: "timestamp", count: 4 });
    resolveBuffer = device.createBuffer({
      size: 32,
      usage: GPU_BUFFER_USAGE.QUERY_RESOLVE | GPU_BUFFER_USAGE.COPY_SRC,
    });
    readBuffer = device.createBuffer({
      size: 32,
      usage: GPU_BUFFER_USAGE.COPY_DST | GPU_BUFFER_USAGE.MAP_READ,
    });
  } catch {
    querySet?.destroy();
    resolveBuffer?.destroy();
    readBuffer?.destroy();
    return null;
  }

  let frame = 0;
  let mapping = false;
  let disposed = false;
  let latestMs: number | undefined;

  return {
    consumeResult(): number | undefined {
      const value = latestMs;
      latestMs = undefined;
      return value;
    },
    shouldSample(): boolean {
      if (disposed || mapping) return false;
      if (readBuffer.mapState && readBuffer.mapState !== "unmapped") return false;
      return frame++ % 6 === 0;
    },
    passWrites(passIndex: 0 | 1) {
      return {
        querySet,
        beginningOfPassWriteIndex: passIndex === 0 ? 0 : 2,
        endOfPassWriteIndex: passIndex === 0 ? 1 : 3,
      };
    },
    resolve(encoder: GPUCommandEncoderLike, twoPass: boolean) {
      const count = twoPass ? 4 : 2;
      encoder.resolveQuerySet(querySet, 0, count, resolveBuffer, 0);
      encoder.copyBufferToBuffer(resolveBuffer, 0, readBuffer, 0, count * 8);
    },
    collect(twoPass: boolean) {
      if (disposed || mapping) return;
      mapping = true;
      readBuffer
        .mapAsync(GPU_MAP_MODE_READ)
        .then(() => {
          if (disposed) return;
          const stamps = new BigUint64Array(readBuffer.getMappedRange());
          let totalNs = 0n;
          if (stamps[1] >= stamps[0]) totalNs += stamps[1] - stamps[0];
          if (twoPass && stamps[3] >= stamps[2]) totalNs += stamps[3] - stamps[2];
          readBuffer.unmap();
          const ms = Number(totalNs) / 1e6;
          if (Number.isFinite(ms) && ms > 0 && ms < 1000) {
            latestMs = ms;
          }
          mapping = false;
        })
        .catch(() => {
          mapping = false;
        });
    },
    dispose() {
      disposed = true;
      querySet.destroy();
      resolveBuffer.destroy();
      readBuffer.destroy();
    },
  };
}

export interface WebGpuFsrHooks {
  readonly canvas: HTMLCanvasElement;
  readonly video: HTMLVideoElement;
  readonly getSize: () => { width: number; height: number };
  readonly getSettings: () => {
    sharpness: number;
    saturation: number;
    brightness: number;
    contrast: number;
  };
  readonly onReady: () => void;
  readonly onUnavailable: () => void;
  readonly onDeviceLost: () => void;
}

export interface WebGpuFsrHandle {
  repaint(): void;
  dispose(): void;
}

export function hasWebGpuSupport(): boolean {
  return typeof navigator !== "undefined" && "gpu" in navigator && Boolean(navigator.gpu);
}

async function hasCompileErrors(module: GPUShaderModuleLike): Promise<boolean> {
  if (typeof module.getCompilationInfo !== "function") return false;
  const info = await module.getCompilationInfo();
  return info.messages.some(msg => msg.type === "error");
}

export async function initWebGpuFsr(
  hooks: WebGpuFsrHooks,
  isCancelled: () => boolean,
): Promise<WebGpuFsrHandle | null> {
  if (!hasWebGpuSupport()) return null;
  const gpu = (navigator as unknown as { gpu?: NavigatorGPULike }).gpu;
  if (!gpu) return null;

  let adapter: GPUAdapterLike | null = null;
  try {
    adapter =
      (await gpu.requestAdapter({ powerPreference: "low-power" })) ?? (await gpu.requestAdapter());
  } catch {
    return null;
  }
  if (!adapter || isCancelled()) return null;

  let hasTimestampQuery = adapter.features.has("timestamp-query");
  let device: GPUDeviceLike | null = null;
  if (hasTimestampQuery) {
    try {
      device = await adapter.requestDevice({ requiredFeatures: ["timestamp-query"] });
    } catch {
      hasTimestampQuery = false;
    }
  }
  if (!device) {
    try {
      device = await adapter.requestDevice();
    } catch {
      return null;
    }
  }
  if (isCancelled()) {
    device.destroy();
    return null;
  }

  const format = gpu.getPreferredCanvasFormat();
  device.pushErrorScope?.("validation");

  let externalModule: GPUShaderModuleLike;
  let intermediateModule: GPUShaderModuleLike;
  let easuPipeline: GPURenderPipelineLike;
  let rcasExternalPipeline: GPURenderPipelineLike;
  let rcasIntermediatePipeline: GPURenderPipelineLike;
  let uniformBuffer: GPUBufferLike;
  let nearestSampler: GPUSamplerLike;
  let linearSampler: GPUSamplerLike;

  try {
    externalModule = device.createShaderModule({ code: externalWgsl });
    intermediateModule = device.createShaderModule({ code: intermediateWgsl });
    if ((await hasCompileErrors(externalModule)) || (await hasCompileErrors(intermediateModule))) {
      await device.popErrorScope?.();
      device.destroy();
      return null;
    }

    easuPipeline = device.createRenderPipeline({
      layout: "auto",
      vertex: { module: externalModule, entryPoint: "vsMain" },
      fragment: { module: externalModule, entryPoint: "fsEasuExternal", targets: [{ format }] },
      primitive: { topology: "triangle-list" },
    });
    rcasExternalPipeline = device.createRenderPipeline({
      layout: "auto",
      vertex: { module: externalModule, entryPoint: "vsMain" },
      fragment: { module: externalModule, entryPoint: "fsRcasExternal", targets: [{ format }] },
      primitive: { topology: "triangle-list" },
    });
    rcasIntermediatePipeline = device.createRenderPipeline({
      layout: "auto",
      vertex: { module: intermediateModule, entryPoint: "vsMain" },
      fragment: {
        module: intermediateModule,
        entryPoint: "fsRcasIntermediate",
        targets: [{ format }],
      },
      primitive: { topology: "triangle-list" },
    });

    uniformBuffer = device.createBuffer({
      size: 64,
      usage: GPU_BUFFER_USAGE.UNIFORM | GPU_BUFFER_USAGE.COPY_DST,
    });
    nearestSampler = device.createSampler({ magFilter: "nearest", minFilter: "nearest" });
    linearSampler = device.createSampler({ magFilter: "linear", minFilter: "linear" });
  } catch {
    await device.popErrorScope?.().catch(() => null);
    device.destroy();
    return null;
  }

  const validationError = await device.popErrorScope?.().catch(() => null);
  if (validationError || isCancelled()) {
    if (validationError) {
      console.warn("WebGPU FSR validation failed, falling back to WebGL", validationError.message);
    }
    uniformBuffer.destroy();
    device.destroy();
    return null;
  }

  // Bind the canvas to WebGPU only after all shaders and pipelines have validated cleanly,
  // so a failed probe leaves the canvas untouched for immediate WebGL fallback.
  const context = hooks.canvas.getContext("webgpu") as unknown as GPUCanvasContextLike | null;
  if (!context) {
    uniformBuffer.destroy();
    device.destroy();
    return null;
  }

  try {
    context.configure({ device, format, alphaMode: "opaque" });
  } catch {
    uniformBuffer.destroy();
    device.destroy();
    return null;
  }

  const maxTextureSize = device.limits?.maxTextureDimension2D || 8192;
  const easuLayout = easuPipeline.getBindGroupLayout(0);
  const rcasExternalLayout = rcasExternalPipeline.getBindGroupLayout(0);
  const rcasIntermediateLayout = rcasIntermediatePipeline.getBindGroupLayout(0);

  let intermediateTex: GPUTextureLike | null = null;
  let intermediateView: GPUTextureViewLike | null = null;
  let intermediateBindGroup: GPUBindGroupLike | null = null;
  let intermediateWidth = 0;
  let intermediateHeight = 0;

  const releaseIntermediate = () => {
    intermediateTex?.destroy();
    intermediateTex = null;
    intermediateView = null;
    intermediateBindGroup = null;
    intermediateWidth = 0;
    intermediateHeight = 0;
  };

  const ensureIntermediate = (targetWidth: number, targetHeight: number) => {
    if (
      intermediateTex &&
      intermediateView &&
      intermediateBindGroup &&
      intermediateWidth === targetWidth &&
      intermediateHeight === targetHeight
    ) {
      return true;
    }
    releaseIntermediate();
    try {
      intermediateTex = device.createTexture({
        size: { width: targetWidth, height: targetHeight },
        format,
        usage: GPU_TEXTURE_USAGE.RENDER_ATTACHMENT | GPU_TEXTURE_USAGE.TEXTURE_BINDING,
      });
      intermediateView = intermediateTex.createView();
      intermediateBindGroup = device.createBindGroup({
        layout: rcasIntermediateLayout,
        entries: [
          { binding: 0, resource: { buffer: uniformBuffer } },
          { binding: 1, resource: linearSampler },
          { binding: 2, resource: intermediateView },
        ],
      });
      intermediateWidth = targetWidth;
      intermediateHeight = targetHeight;
      return true;
    } catch {
      releaseIntermediate();
      return false;
    }
  };

  const uniformData = new Float32Array(16);
  const prevUniformData = new Float32Array(16);
  prevUniformData.fill(Number.NaN);

  hooks.canvas.hidden = true;
  let configured = true;
  let ready = false;
  let disposed = false;
  let consecutiveFailures = 0;
  let timer: ReturnType<typeof createWebGpuTimer> | undefined;
  let cancelSchedule: (() => void) | null = null;

  const cleanup = (notifyUnavailable: boolean) => {
    if (disposed) return;
    disposed = true;
    cancelSchedule?.();
    cancelSchedule = null;
    timer?.dispose();
    timer = undefined;
    if (notifyUnavailable && ready) {
      ready = false;
      hooks.onUnavailable();
    }
    releaseIntermediate();
    try {
      context.unconfigure();
    } catch {
      // ignore unconfigure errors on lost context
    }
    uniformBuffer.destroy();
    device.destroy();
  };

  const failToFallback = () => {
    hooks.canvas.hidden = true;
    cleanup(true);
    hooks.onDeviceLost();
  };

  const drawFrame = (isVideoFrame: boolean) => {
    if (disposed) return;
    const { width: cssWidth, height: cssHeight } = hooks.getSize();
    if (cssWidth <= 0 || cssHeight <= 0) return;

    const { video } = hooks;
    if (
      video.readyState < HTMLMediaElement.HAVE_CURRENT_DATA ||
      !video.videoWidth ||
      !video.videoHeight
    ) {
      return;
    }
    if (!isVideoFrame && !ready) return;

    const samples = isVideoFrame ? frameWindows.get(video) : undefined;
    if (isVideoFrame) {
      if (samples && timer === undefined) {
        timer = createWebGpuTimer(device, hasTimestampQuery);
      }
      if (!samples && timer) {
        timer.dispose();
        timer = undefined;
      }
    }
    const gpuMs = samples ? timer?.consumeResult() : undefined;
    const measureGpu = Boolean(samples && timer?.shouldSample());
    const started = samples ? performance.now() : 0;

    const { width: canvasWidth, height: canvasHeight } = computeCanvasSize(
      cssWidth,
      cssHeight,
      window.devicePixelRatio || 1,
      maxTextureSize,
    );
    if (!configured || hooks.canvas.width !== canvasWidth || hooks.canvas.height !== canvasHeight) {
      hooks.canvas.width = canvasWidth;
      hooks.canvas.height = canvasHeight;
      try {
        context.configure({ device, format, alphaMode: "opaque" });
        configured = true;
      } catch {
        failToFallback();
        return;
      }
    }

    let externalTexture: GPUExternalTextureLike | null = null;
    let wrappedFrame: VideoFrame | null = null;
    try {
      externalTexture = device.importExternalTexture({ source: video });
    } catch {
      if (typeof VideoFrame === "function") {
        try {
          wrappedFrame = new VideoFrame(video);
          externalTexture = device.importExternalTexture({ source: wrappedFrame });
        } catch {
          wrappedFrame?.close();
          wrappedFrame = null;
        }
      }
    }

    if (!externalTexture) {
      if (isVideoFrame && ++consecutiveFailures >= 6) {
        failToFallback();
      }
      return;
    }
    consecutiveFailures = 0;

    const vw = video.videoWidth;
    const vh = video.videoHeight;
    let mode = selectFsrMode(vw, vh, canvasWidth, canvasHeight);
    if (mode === "easu-rcas" && !ensureIntermediate(canvasWidth, canvasHeight)) {
      mode = "rcas";
    }
    if (mode === "rcas" && intermediateTex) {
      releaseIntermediate();
    }

    const [c0, c1, c2, c3] = easuCon0(vw, vh, canvasWidth, canvasHeight);
    const [stepX, stepY] = rcasStep(mode, vw, vh, canvasWidth, canvasHeight);
    const settings = hooks.getSettings();
    const clampedSharpness = Math.min(1, Math.max(0, settings.sharpness));
    const hasColorAdjust =
      settings.saturation !== 1 || settings.brightness !== 1 || settings.contrast !== 1 ? 1 : 0;

    uniformData[0] = c0;
    uniformData[1] = c1;
    uniformData[2] = c2;
    uniformData[3] = c3;
    uniformData[4] = 1 / vw;
    uniformData[5] = 1 / vh;
    uniformData[6] = stepX;
    uniformData[7] = stepY;
    uniformData[8] = clampedSharpness;
    uniformData[9] = settings.saturation;
    uniformData[10] = settings.brightness;
    uniformData[11] = settings.contrast;
    uniformData[12] = hasColorAdjust;

    let uniformsChanged = false;
    for (let idx = 0; idx < 13; idx++) {
      if (uniformData[idx] !== prevUniformData[idx]) {
        prevUniformData[idx] = uniformData[idx];
        uniformsChanged = true;
      }
    }

    try {
      if (uniformsChanged) {
        device.queue.writeBuffer(uniformBuffer, 0, uniformData);
      }

      const canvasView = context.getCurrentTexture().createView();
      const encoder = device.createCommandEncoder();
      const twoPass =
        mode === "easu-rcas" && intermediateView !== null && intermediateBindGroup !== null;

      if (twoPass && intermediateView && intermediateBindGroup) {
        const easuBindGroup = device.createBindGroup({
          layout: easuLayout,
          entries: [
            { binding: 0, resource: { buffer: uniformBuffer } },
            { binding: 1, resource: nearestSampler },
            { binding: 2, resource: externalTexture },
          ],
        });
        const pass1 = encoder.beginRenderPass({
          colorAttachments: [
            {
              view: intermediateView,
              loadOp: "clear",
              storeOp: "store",
              clearValue: { r: 0, g: 0, b: 0, a: 1 },
            },
          ],
          timestampWrites: measureGpu ? timer?.passWrites(0) : undefined,
        });
        pass1.setPipeline(easuPipeline);
        pass1.setBindGroup(0, easuBindGroup);
        pass1.draw(3);
        pass1.end();

        const pass2 = encoder.beginRenderPass({
          colorAttachments: [
            {
              view: canvasView,
              loadOp: "clear",
              storeOp: "store",
              clearValue: { r: 0, g: 0, b: 0, a: 1 },
            },
          ],
          timestampWrites: measureGpu ? timer?.passWrites(1) : undefined,
        });
        pass2.setPipeline(rcasIntermediatePipeline);
        pass2.setBindGroup(0, intermediateBindGroup);
        pass2.draw(3);
        pass2.end();
      } else {
        const rcasBindGroup = device.createBindGroup({
          layout: rcasExternalLayout,
          entries: [
            { binding: 0, resource: { buffer: uniformBuffer } },
            { binding: 1, resource: linearSampler },
            { binding: 2, resource: externalTexture },
          ],
        });
        const pass = encoder.beginRenderPass({
          colorAttachments: [
            {
              view: canvasView,
              loadOp: "clear",
              storeOp: "store",
              clearValue: { r: 0, g: 0, b: 0, a: 1 },
            },
          ],
          timestampWrites: measureGpu ? timer?.passWrites(0) : undefined,
        });
        pass.setPipeline(rcasExternalPipeline);
        pass.setBindGroup(0, rcasBindGroup);
        pass.draw(3);
        pass.end();
      }

      if (measureGpu) {
        timer?.resolve(encoder, twoPass);
      }
      device.queue.submit([encoder.finish()]);
      if (measureGpu) {
        timer?.collect(twoPass);
      }
    } catch {
      wrappedFrame?.close();
      if (isVideoFrame && ++consecutiveFailures >= 3) {
        failToFallback();
      }
      return;
    }

    wrappedFrame?.close();

    if (samples) {
      samples.draw(performance.now() - started, gpuMs, "WebGPU");
    }
    if (!ready) {
      ready = true;
      hooks.canvas.hidden = false;
      hooks.onReady();
    }
  };

  device.lost
    .then(info => {
      if (disposed || info.reason === "destroyed") return;
      failToFallback();
    })
    .catch(() => null);

  cancelSchedule = scheduleCas(hooks.video, () => drawFrame(true));

  return {
    repaint() {
      drawFrame(false);
    },
    dispose() {
      cleanup(true);
    },
  };
}
