import { useEffect, useRef, useState } from "react";

import {
  computeCanvasSize,
  easuCon0,
  gpuTimer,
  rcasStep,
  scheduleCas,
  selectFsrMode,
} from "@/video/cas";
import { frameWindows } from "@/video/timing";
import { hasWebGpuSupport, initWebGpuFsr, type WebGpuFsrHandle } from "@/video/webgpuFsr";

const easuVertexShaderSource = `
attribute vec2 aPosition;

void main() {
  gl_Position = vec4(aPosition, 0.0, 1.0);
}
`;

const easuFragmentShaderSource = `
#ifdef GL_FRAGMENT_PRECISION_HIGH
precision highp float;
#else
precision mediump float;
#endif

uniform sampler2D uTexture;
uniform vec2 uOutputSize;
uniform vec2 uInvInputSize;
uniform vec4 uCon0;

float easuLuma(vec3 color) {
  return color.b * 0.5 + (color.r * 0.5 + color.g);
}

void easuSet(
  inout vec2 dir,
  inout float len,
  float w,
  float lA,
  float lB,
  float lC,
  float lD,
  float lE
) {
  float lenX = max(abs(lD - lC), abs(lC - lB));
  float dirX = lD - lB;
  dir.x += dirX * w;
  lenX = clamp(abs(dirX) / max(lenX, 0.00001), 0.0, 1.0);
  lenX *= lenX;
  len += lenX * w;

  float lenY = max(abs(lE - lC), abs(lC - lA));
  float dirY = lE - lA;
  dir.y += dirY * w;
  lenY = clamp(abs(dirY) / max(lenY, 0.00001), 0.0, 1.0);
  lenY *= lenY;
  len += lenY * w;
}

void easuTap(
  inout vec3 aC,
  inout float aW,
  vec2 off,
  vec2 dir,
  vec2 len2,
  float lob,
  float clp,
  vec3 color
) {
  vec2 v = vec2(
    off.x * dir.x + off.y * dir.y,
    off.x * (-dir.y) + off.y * dir.x
  ) * len2;
  float d2 = min(dot(v, v), clp);
  float wB = 0.4 * d2 - 1.0;
  float wA = lob * d2 - 1.0;
  wB *= wB;
  wA *= wA;
  wB = 1.5625 * wB - 0.5625;
  float w = wB * wA;
  aC += color * w;
  aW += w;
}

void main() {
  // Port of AMD FidelityFX FSR 1.0 FsrEasuF (ffx_fsr1.h).
  vec2 ip = floor(vec2(gl_FragCoord.x, uOutputSize.y - gl_FragCoord.y));
  vec2 pp = ip * uCon0.xy + uCon0.zw;
  vec2 fp = floor(pp);
  pp -= fp;

  vec2 baseUv = (fp + vec2(0.5)) * uInvInputSize;
  vec2 dx = vec2(uInvInputSize.x, 0.0);
  vec2 dy = vec2(0.0, uInvInputSize.y);

  vec3 b = texture2D(uTexture, baseUv - dy).rgb;
  vec3 c = texture2D(uTexture, baseUv + dx - dy).rgb;
  vec3 e = texture2D(uTexture, baseUv - dx).rgb;
  vec3 f = texture2D(uTexture, baseUv).rgb;
  vec3 g = texture2D(uTexture, baseUv + dx).rgb;
  vec3 h = texture2D(uTexture, baseUv + 2.0 * dx).rgb;
  vec3 i = texture2D(uTexture, baseUv - dx + dy).rgb;
  vec3 j = texture2D(uTexture, baseUv + dy).rgb;
  vec3 k = texture2D(uTexture, baseUv + dx + dy).rgb;
  vec3 l = texture2D(uTexture, baseUv + 2.0 * dx + dy).rgb;
  vec3 n = texture2D(uTexture, baseUv + 2.0 * dy).rgb;
  vec3 o = texture2D(uTexture, baseUv + dx + 2.0 * dy).rgb;

  float bL = easuLuma(b);
  float cL = easuLuma(c);
  float eL = easuLuma(e);
  float fL = easuLuma(f);
  float gL = easuLuma(g);
  float hL = easuLuma(h);
  float iL = easuLuma(i);
  float jL = easuLuma(j);
  float kL = easuLuma(k);
  float lL = easuLuma(l);
  float nL = easuLuma(n);
  float oL = easuLuma(o);

  vec2 dir = vec2(0.0);
  float len = 0.0;
  easuSet(dir, len, (1.0 - pp.x) * (1.0 - pp.y), bL, eL, fL, gL, jL);
  easuSet(dir, len, pp.x * (1.0 - pp.y), cL, fL, gL, hL, kL);
  easuSet(dir, len, (1.0 - pp.x) * pp.y, fL, iL, jL, kL, nL);
  easuSet(dir, len, pp.x * pp.y, gL, jL, kL, lL, oL);

  vec2 dir2 = dir * dir;
  float dirR = dir2.x + dir2.y;
  bool zro = dirR < (1.0 / 32768.0);
  dirR = inversesqrt(max(dirR, 1.0 / 32768.0));
  dir = zro ? vec2(1.0, 0.0) : dir * dirR;

  len *= 0.5;
  len *= len;

  float stretch = dot(dir, dir) / max(abs(dir.x), abs(dir.y));
  vec2 len2 = vec2(1.0 + (stretch - 1.0) * len, 1.0 - 0.5 * len);
  float lob = 0.5 - 0.29 * len;
  float clp = 1.0 / lob;

  vec3 min4 = min(min(f, g), min(j, k));
  vec3 max4 = max(max(f, g), max(j, k));

  vec3 aC = vec3(0.0);
  float aW = 0.0;
  easuTap(aC, aW, vec2( 0.0, -1.0) - pp, dir, len2, lob, clp, b);
  easuTap(aC, aW, vec2( 1.0, -1.0) - pp, dir, len2, lob, clp, c);
  easuTap(aC, aW, vec2(-1.0,  0.0) - pp, dir, len2, lob, clp, e);
  easuTap(aC, aW, vec2( 0.0,  0.0) - pp, dir, len2, lob, clp, f);
  easuTap(aC, aW, vec2( 1.0,  0.0) - pp, dir, len2, lob, clp, g);
  easuTap(aC, aW, vec2( 2.0,  0.0) - pp, dir, len2, lob, clp, h);
  easuTap(aC, aW, vec2(-1.0,  1.0) - pp, dir, len2, lob, clp, i);
  easuTap(aC, aW, vec2( 0.0,  1.0) - pp, dir, len2, lob, clp, j);
  easuTap(aC, aW, vec2( 1.0,  1.0) - pp, dir, len2, lob, clp, k);
  easuTap(aC, aW, vec2( 2.0,  1.0) - pp, dir, len2, lob, clp, l);
  easuTap(aC, aW, vec2( 0.0,  2.0) - pp, dir, len2, lob, clp, n);
  easuTap(aC, aW, vec2( 1.0,  2.0) - pp, dir, len2, lob, clp, o);

  vec3 color = clamp(aC / max(aW, 0.00001), min4, max4);
  gl_FragColor = vec4(color, 1.0);
}
`;

const rcasVertexShaderSource = `
attribute vec2 aPosition;

uniform vec2 uStep;
uniform float uFlipY;

varying vec2 vUv;
varying vec4 vCrossX;
varying vec4 vCrossY;

void main() {
  vec2 uv = vec2(aPosition.x * 0.5 + 0.5, 0.5 + aPosition.y * 0.5 * uFlipY);
  vUv = uv;
  vCrossX = vec4(uv.x - uStep.x, uv.y, uv.x + uStep.x, uv.y);
  vCrossY = vec4(uv.x, uv.y - uStep.y, uv.x, uv.y + uStep.y);
  gl_Position = vec4(aPosition, 0.0, 1.0);
}
`;

const rcasFragmentShaderSource = `
#ifdef GL_FRAGMENT_PRECISION_HIGH
precision highp float;
#else
precision mediump float;
#endif

uniform sampler2D uTexture;
uniform float uSharpness;
uniform float uSaturation;
uniform float uBrightness;
uniform float uContrast;
uniform float uHasColorAdjust;

varying vec2 vUv;
varying vec4 vCrossX;
varying vec4 vCrossY;

const float FSR_RCAS_LIMIT = 0.25 - (1.0 / 16.0);

vec3 adjustColor(vec3 color) {
  float luma = dot(color, vec3(0.2126, 0.7152, 0.0722));
  color = mix(vec3(luma), color, uSaturation);
  color *= uBrightness;
  color = (color - 0.5) * uContrast + 0.5;
  return clamp(color, 0.0, 1.0);
}

void main() {
  // Port of AMD FidelityFX FSR 1.0 FsrRcasF with FSR_RCAS_DENOISE (ffx_fsr1.h).
  vec3 b = texture2D(uTexture, vCrossY.xy).rgb;
  vec3 d = texture2D(uTexture, vCrossX.xy).rgb;
  vec3 e = texture2D(uTexture, vUv).rgb;
  vec3 f = texture2D(uTexture, vCrossX.zw).rgb;
  vec3 h = texture2D(uTexture, vCrossY.zw).rgb;

  float bL = b.b * 0.5 + (b.r * 0.5 + b.g);
  float dL = d.b * 0.5 + (d.r * 0.5 + d.g);
  float eL = e.b * 0.5 + (e.r * 0.5 + e.g);
  float fL = f.b * 0.5 + (f.r * 0.5 + f.g);
  float hL = h.b * 0.5 + (h.r * 0.5 + h.g);

  float nz = 0.25 * (bL + dL + fL + hL) - eL;
  float rangeL =
    max(max(max(bL, dL), max(fL, hL)), eL) -
    min(min(min(bL, dL), min(fL, hL)), eL);
  nz = clamp(abs(nz) / max(rangeL, 0.00001), 0.0, 1.0);
  nz = 1.0 - 0.5 * nz;

  vec3 mn4 = min(min(b, d), min(f, h));
  vec3 mx4 = max(max(b, d), max(f, h));
  vec3 hitMin = min(mn4, e) / max(4.0 * mx4, vec3(0.00001));
  vec3 hitMax = (1.0 - max(mx4, e)) / min(4.0 * mn4 - 4.0, vec3(-0.00001));
  vec3 lobeRGB = max(-hitMin, hitMax);
  float maxLobe = max(lobeRGB.r, max(lobeRGB.g, lobeRGB.b));
  float lobe = max(-FSR_RCAS_LIMIT, min(maxLobe, 0.0)) * uSharpness * nz;

  vec3 color = (lobe * (b + d + f + h) + e) / (4.0 * lobe + 1.0);
  color = clamp(color, 0.0, 1.0);
  if (uHasColorAdjust > 0.5) {
    color = adjustColor(color);
  }

  gl_FragColor = vec4(color, 1.0);
}
`;

interface VideoCasCanvasProps {
  readonly video: HTMLVideoElement | null;
  readonly width: number;
  readonly height: number;
  readonly sharpness: number;
  readonly saturation: number;
  readonly brightness: number;
  readonly contrast: number;
  readonly onReady?: () => void;
  readonly onUnavailable?: () => void;
}

function createShader(gl: WebGLRenderingContext, type: number, source: string) {
  const shader = gl.createShader(type);
  if (!shader) return null;

  gl.shaderSource(shader, source);
  gl.compileShader(shader);

  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    console.warn("FSR shader compile failed", gl.getShaderInfoLog(shader));
    gl.deleteShader(shader);
    return null;
  }

  return shader;
}

function createProgram(gl: WebGLRenderingContext, vertexSource: string, fragmentSource: string) {
  const vertexShader = createShader(gl, gl.VERTEX_SHADER, vertexSource);
  const fragmentShader = createShader(gl, gl.FRAGMENT_SHADER, fragmentSource);
  if (!vertexShader || !fragmentShader) {
    if (vertexShader) gl.deleteShader(vertexShader);
    if (fragmentShader) gl.deleteShader(fragmentShader);
    return null;
  }

  const program = gl.createProgram();
  if (!program) {
    gl.deleteShader(vertexShader);
    gl.deleteShader(fragmentShader);
    return null;
  }

  gl.attachShader(program, vertexShader);
  gl.attachShader(program, fragmentShader);
  gl.bindAttribLocation(program, 0, "aPosition");
  gl.linkProgram(program);
  gl.deleteShader(vertexShader);
  gl.deleteShader(fragmentShader);

  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    console.warn("FSR program link failed", gl.getProgramInfoLog(program));
    gl.deleteProgram(program);
    return null;
  }

  return program;
}

interface WebGlMountHooks {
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
  readonly onContextRestored: () => void;
}

function mountWebGlFsr(hooks: WebGlMountHooks): WebGpuFsrHandle | null {
  const { canvas, video } = hooks;
  const gl = canvas.getContext("webgl", {
    alpha: false,
    antialias: false,
    depth: false,
    powerPreference: "low-power",
    preserveDrawingBuffer: false,
    stencil: false,
  });
  if (!gl) {
    hooks.onUnavailable();
    return null;
  }

  const easuProgram = createProgram(gl, easuVertexShaderSource, easuFragmentShaderSource);
  const rcasProgram = createProgram(gl, rcasVertexShaderSource, rcasFragmentShaderSource);
  if (!easuProgram || !rcasProgram) {
    if (easuProgram) gl.deleteProgram(easuProgram);
    if (rcasProgram) gl.deleteProgram(rcasProgram);
    hooks.onUnavailable();
    return null;
  }

  const buffer = gl.createBuffer();
  const videoTexture = gl.createTexture();
  if (!buffer || !videoTexture) {
    if (buffer) gl.deleteBuffer(buffer);
    if (videoTexture) gl.deleteTexture(videoTexture);
    gl.deleteProgram(easuProgram);
    gl.deleteProgram(rcasProgram);
    hooks.onUnavailable();
    return null;
  }

  gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
  gl.bufferData(
    gl.ARRAY_BUFFER,
    new Float32Array([-1, -1, 1, -1, -1, 1, -1, 1, 1, -1, 1, 1]),
    gl.STATIC_DRAW,
  );
  gl.enableVertexAttribArray(0);
  gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);

  gl.activeTexture(gl.TEXTURE0);
  gl.bindTexture(gl.TEXTURE_2D, videoTexture);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);

  const easuTextureUniform = gl.getUniformLocation(easuProgram, "uTexture");
  const easuOutputSizeUniform = gl.getUniformLocation(easuProgram, "uOutputSize");
  const easuInvInputSizeUniform = gl.getUniformLocation(easuProgram, "uInvInputSize");
  const easuCon0Uniform = gl.getUniformLocation(easuProgram, "uCon0");

  const rcasTextureUniform = gl.getUniformLocation(rcasProgram, "uTexture");
  const rcasStepUniform = gl.getUniformLocation(rcasProgram, "uStep");
  const rcasFlipYUniform = gl.getUniformLocation(rcasProgram, "uFlipY");
  const rcasSharpnessUniform = gl.getUniformLocation(rcasProgram, "uSharpness");
  const rcasSaturationUniform = gl.getUniformLocation(rcasProgram, "uSaturation");
  const rcasBrightnessUniform = gl.getUniformLocation(rcasProgram, "uBrightness");
  const rcasContrastUniform = gl.getUniformLocation(rcasProgram, "uContrast");
  const rcasHasColorAdjustUniform = gl.getUniformLocation(rcasProgram, "uHasColorAdjust");

  gl.useProgram(easuProgram);
  gl.uniform1i(easuTextureUniform, 0);
  gl.useProgram(rcasProgram);
  gl.uniform1i(rcasTextureUniform, 0);

  const maxTextureSize = Number(gl.getParameter(gl.MAX_TEXTURE_SIZE)) || 4096;

  let videoFilter: number = gl.LINEAR;
  let videoTexWidth = 0;
  let videoTexHeight = 0;

  let fbo: WebGLFramebuffer | null = null;
  let fboTexture: WebGLTexture | null = null;
  let fboWidth = 0;
  let fboHeight = 0;

  const releaseFbo = () => {
    if (fbo) gl.deleteFramebuffer(fbo);
    if (fboTexture) gl.deleteTexture(fboTexture);
    fbo = null;
    fboTexture = null;
    fboWidth = 0;
    fboHeight = 0;
  };

  const ensureFbo = (targetWidth: number, targetHeight: number) => {
    if (fbo && fboTexture && fboWidth === targetWidth && fboHeight === targetHeight) {
      return true;
    }
    if (!fbo) fbo = gl.createFramebuffer();
    if (!fboTexture) {
      fboTexture = gl.createTexture();
      if (fboTexture) {
        gl.bindTexture(gl.TEXTURE_2D, fboTexture);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
      }
    }
    if (!fbo || !fboTexture) {
      releaseFbo();
      return false;
    }

    gl.bindTexture(gl.TEXTURE_2D, fboTexture);
    gl.texImage2D(
      gl.TEXTURE_2D,
      0,
      gl.RGBA,
      targetWidth,
      targetHeight,
      0,
      gl.RGBA,
      gl.UNSIGNED_BYTE,
      null,
    );
    gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, fboTexture, 0);
    const complete = gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE;
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    if (!complete) {
      releaseFbo();
      return false;
    }

    fboWidth = targetWidth;
    fboHeight = targetHeight;
    return true;
  };

  canvas.hidden = true;
  let ready = false;
  let contextLost = false;
  let disposed = false;
  let timer: ReturnType<typeof gpuTimer> | null;

  const drawFrame = (uploadVideo: boolean) => {
    if (contextLost || disposed) return;
    const { width: cssWidth, height: cssHeight } = hooks.getSize();
    if (cssWidth <= 0 || cssHeight <= 0) return;

    if (uploadVideo) {
      if (
        video.readyState < HTMLMediaElement.HAVE_CURRENT_DATA ||
        !video.videoWidth ||
        !video.videoHeight
      ) {
        return;
      }
    } else if (!ready || videoTexWidth <= 0 || videoTexHeight <= 0) {
      return;
    }

    const samples = uploadVideo ? frameWindows.get(video) : undefined;
    if (uploadVideo) {
      if (samples && timer === undefined) timer = gpuTimer(gl) ?? null;
      if (!samples && timer) {
        timer.dispose();
        timer = undefined;
      }
    }
    const gpuMs = samples ? timer?.begin() : undefined;
    const started = samples ? performance.now() : 0;

    const { width: canvasWidth, height: canvasHeight } = computeCanvasSize(
      cssWidth,
      cssHeight,
      window.devicePixelRatio || 1,
      maxTextureSize,
    );
    if (canvas.width !== canvasWidth || canvas.height !== canvasHeight) {
      canvas.width = canvasWidth;
      canvas.height = canvasHeight;
    }

    gl.activeTexture(gl.TEXTURE0);
    gl.bindTexture(gl.TEXTURE_2D, videoTexture);
    if (uploadVideo) {
      // Use texImage2D (not texSubImage2D) for HTMLVideoElement: WebKit's GPU
      // fast path (copyTextureFromMedia) only hooks full-level texImage2D uploads.
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, video);
      videoTexWidth = video.videoWidth;
      videoTexHeight = video.videoHeight;
    }

    let mode = selectFsrMode(videoTexWidth, videoTexHeight, canvas.width, canvas.height);
    if (mode === "easu-rcas" && !ensureFbo(canvas.width, canvas.height)) {
      mode = "rcas";
    }
    if (mode === "rcas" && fbo) {
      releaseFbo();
    }

    const desiredFilter = mode === "easu-rcas" ? gl.NEAREST : gl.LINEAR;
    if (videoFilter !== desiredFilter) {
      gl.bindTexture(gl.TEXTURE_2D, videoTexture);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, desiredFilter);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, desiredFilter);
      videoFilter = desiredFilter;
    }

    if (mode === "easu-rcas") {
      const [c0, c1, c2, c3] = easuCon0(videoTexWidth, videoTexHeight, canvas.width, canvas.height);
      gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
      gl.viewport(0, 0, canvas.width, canvas.height);
      gl.useProgram(easuProgram);
      gl.bindTexture(gl.TEXTURE_2D, videoTexture);
      gl.uniform2f(easuOutputSizeUniform, canvas.width, canvas.height);
      gl.uniform2f(easuInvInputSizeUniform, 1 / videoTexWidth, 1 / videoTexHeight);
      gl.uniform4f(easuCon0Uniform, c0, c1, c2, c3);
      gl.drawArrays(gl.TRIANGLES, 0, 6);
    }

    const [stepX, stepY] = rcasStep(
      mode,
      videoTexWidth,
      videoTexHeight,
      canvas.width,
      canvas.height,
    );
    const current = hooks.getSettings();
    const clampedSharpness = Math.min(1, Math.max(0, current.sharpness));
    const hasColorAdjust =
      current.saturation !== 1 || current.brightness !== 1 || current.contrast !== 1 ? 1 : 0;

    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.viewport(0, 0, canvas.width, canvas.height);
    gl.useProgram(rcasProgram);
    gl.bindTexture(gl.TEXTURE_2D, mode === "easu-rcas" ? fboTexture : videoTexture);
    gl.uniform2f(rcasStepUniform, stepX, stepY);
    gl.uniform1f(rcasFlipYUniform, mode === "easu-rcas" ? 1 : -1);
    gl.uniform1f(rcasSharpnessUniform, clampedSharpness);
    gl.uniform1f(rcasSaturationUniform, current.saturation);
    gl.uniform1f(rcasBrightnessUniform, current.brightness);
    gl.uniform1f(rcasContrastUniform, current.contrast);
    gl.uniform1f(rcasHasColorAdjustUniform, hasColorAdjust);
    gl.drawArrays(gl.TRIANGLES, 0, 6);

    if (samples) {
      timer?.end();
      samples.draw(performance.now() - started, gpuMs, "WebGL");
    }
    if (!ready) {
      ready = true;
      canvas.hidden = false;
      hooks.onReady();
    }
  };

  // Keep the direct video visible until the first successful draw.
  const cancel = scheduleCas(video, () => drawFrame(true));
  const lost = (event: Event) => {
    event.preventDefault();
    contextLost = true;
    ready = false;
    cancel();
    canvas.hidden = true;
    hooks.onUnavailable();
  };
  const restored = () => {
    if (!disposed) hooks.onContextRestored();
  };
  canvas.addEventListener("webglcontextlost", lost);
  canvas.addEventListener("webglcontextrestored", restored);

  return {
    repaint() {
      drawFrame(false);
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      canvas.removeEventListener("webglcontextlost", lost);
      canvas.removeEventListener("webglcontextrestored", restored);
      cancel();
      if (ready) hooks.onUnavailable();
      if (!contextLost) {
        timer?.dispose();
        releaseFbo();
        gl.deleteTexture(videoTexture);
        gl.deleteBuffer(buffer);
        gl.deleteProgram(easuProgram);
        gl.deleteProgram(rcasProgram);
      }
    },
  };
}

export default function VideoCasCanvas({
  video,
  width,
  height,
  sharpness,
  saturation,
  brightness,
  contrast,
  onReady,
  onUnavailable,
}: VideoCasCanvasProps) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const sizeRef = useRef({ width, height });
  const settingsRef = useRef({ sharpness, saturation, brightness, contrast });
  const callbacksRef = useRef({ onReady, onUnavailable });
  const repaintRef = useRef<(() => void) | null>(null);
  const [contextGeneration, setContextGeneration] = useState(0);
  const [canvasKey, setCanvasKey] = useState(0);
  const [forceWebGl, setForceWebGl] = useState(false);

  useEffect(() => {
    callbacksRef.current = { onReady, onUnavailable };
  }, [onReady, onUnavailable]);

  useEffect(() => {
    sizeRef.current = { width, height };
    settingsRef.current = { sharpness, saturation, brightness, contrast };
    repaintRef.current?.();
  }, [brightness, contrast, height, saturation, sharpness, width]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || !video) return;

    let cancelled = false;
    let active: WebGpuFsrHandle | null = null;

    const startWebGl = () => {
      if (cancelled) return;
      active = mountWebGlFsr({
        canvas,
        video,
        getSize: () => sizeRef.current,
        getSettings: () => settingsRef.current,
        onReady: () => callbacksRef.current.onReady?.(),
        onUnavailable: () => callbacksRef.current.onUnavailable?.(),
        onContextRestored: () => setContextGeneration(generation => generation + 1),
      });
      repaintRef.current = active ? () => active?.repaint() : null;
    };

    // Prefer zero-copy WebGPU external textures (avoids WebKit's ~10 ms WebGL
    // CVPixelBuffer conversion + synchronous IPC stall), falling back to WebGL.
    if (!forceWebGl && hasWebGpuSupport()) {
      void initWebGpuFsr(
        {
          canvas,
          video,
          getSize: () => sizeRef.current,
          getSettings: () => settingsRef.current,
          onReady: () => callbacksRef.current.onReady?.(),
          onUnavailable: () => callbacksRef.current.onUnavailable?.(),
          onDeviceLost: () => {
            if (!cancelled) {
              setForceWebGl(true);
              setCanvasKey(key => key + 1);
            }
          },
        },
        () => cancelled,
      ).then(handle => {
        if (cancelled) {
          handle?.dispose();
          return;
        }
        if (handle) {
          active = handle;
          repaintRef.current = () => handle.repaint();
        } else {
          startWebGl();
        }
      });
    } else {
      startWebGl();
    }

    return () => {
      cancelled = true;
      repaintRef.current = null;
      active?.dispose();
      active = null;
    };
  }, [canvasKey, contextGeneration, forceWebGl, video]);

  return (
    <canvas
      key={canvasKey}
      ref={canvasRef}
      className="pointer-events-none absolute inset-0 h-full w-full"
    />
  );
}
