// eslint-disable-next-line import/no-unresolved -- Vite loads shader source with ?raw.
import shaderSource from "./cas.glsl?raw";
import { gpuTimer, type CasRenderer } from "./cas";

const vertexSource = `
attribute vec2 position;
void main() { gl_Position = vec4(position, 0.0, 1.0); }
`;

export function createWebGlCas(canvas: HTMLCanvasElement): CasRenderer {
  const gl = canvas.getContext("webgl", {
    alpha: false,
    antialias: false,
    depth: false,
    stencil: false,
    powerPreference: "low-power",
  });
  if (!gl) throw new Error("WebGL unavailable");

  const program = gl.createProgram();
  const buffer = gl.createBuffer();
  const texture = gl.createTexture();
  let timer: ReturnType<typeof gpuTimer> | null;
  const dispose = () => {
    timer?.dispose();
    gl.deleteTexture(texture);
    gl.deleteBuffer(buffer);
    gl.deleteProgram(program);
  };

  try {
    if (!program || !buffer || !texture) throw new Error("Unable to allocate WebGL resources");
    const attach = (type: number, source: string) => {
      const shader = gl.createShader(type);
      if (!shader) throw new Error("Unable to create CAS shader");
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      gl.attachShader(program, shader);
      gl.deleteShader(shader);
    };
    attach(gl.VERTEX_SHADER, vertexSource);
    attach(gl.FRAGMENT_SHADER, shaderSource);
    gl.bindAttribLocation(program, 0, "position");
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
      throw new Error(gl.getProgramInfoLog(program) || "CAS shader link failed");
    }
    gl.useProgram(program);
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW);
    gl.enableVertexAttribArray(0);
    gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);
    gl.bindTexture(gl.TEXTURE_2D, texture);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
    gl.uniform1i(gl.getUniformLocation(program, "video"), 0);
  } catch (error) {
    dispose();
    throw error;
  }

  const geometry = gl.getUniformLocation(program, "geometry");
  const grading = gl.getUniformLocation(program, "grading");
  const outputHeight = gl.getUniformLocation(program, "outputHeight");
  const maxSize = gl.getParameter(gl.MAX_TEXTURE_SIZE) as number;
  let previous: Float32Array | undefined;

  return {
    maxSize,
    get gpuTimer() {
      return timer === undefined ? undefined : !!timer;
    },
    draw(video, params, newFrame, measure) {
      if (measure && timer === undefined) timer = gpuTimer(gl) ?? null;
      if (newFrame && !measure && timer) {
        timer.dispose();
        timer = undefined;
      }
      const sourceChanged = !previous || previous[0] !== params[0] || previous[1] !== params[1];
      if (sourceChanged && (video.videoWidth > maxSize || video.videoHeight > maxSize)) {
        throw new Error("CAS input exceeds WebGL limits");
      }
      const gpuMs = measure ? timer?.begin() : undefined;
      if (newFrame || sourceChanged) {
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, video);
      }
      if (params !== previous) {
        gl.viewport(0, 0, canvas.width, canvas.height);
        gl.uniform4fv(geometry, params.subarray(0, 4));
        gl.uniform4fv(grading, params.subarray(4));
        gl.uniform1f(outputHeight, canvas.height);
        previous = params;
      }
      gl.drawArrays(gl.TRIANGLES, 0, 3);
      if (measure) timer?.end();
      // Avoid a synchronous error check on ordinary frame uploads.
      if (sourceChanged && gl.getError() !== gl.NO_ERROR) throw new Error("CAS draw failed");
      return gpuMs;
    },
    dispose,
  };
}
