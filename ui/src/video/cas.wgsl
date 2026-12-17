struct Params {
  geometry: vec4f, // inverse source size, source / output size
  grading: vec4f,  // CAS peak, saturation, brightness, contrast
}

@group(0) @binding(0) var<uniform> params: Params;
@group(0) @binding(1) var nearest: sampler;
@group(0) @binding(2) var video: texture_external;

@vertex
fn vertex(@builtin(vertex_index) i: u32) -> @builtin(position) vec4f {
  return vec4f(f32((i << 1u) & 2u) * 2.0 - 1.0, f32(i & 2u) * 2.0 - 1.0, 0.0, 1.0);
}

fn sampleAt(uv: vec2f) -> vec3f {
  return textureSampleBaseClampToEdge(video, nearest, uv).rgb;
}

// Same five-tap and scaled CAS kernels as cas.glsl.
fn sharpen(pixel: vec2f) -> vec3f {
  let geometry = params.geometry;
  let pos = pixel * geometry.zw - 0.5;
  let uv = (floor(pos) + 0.5) * geometry.xy;
  let x = vec2f(geometry.x, 0.0);
  let y = vec2f(0.0, geometry.y);

  let b = sampleAt(uv - y);
  let e = sampleAt(uv - x);
  let f = sampleAt(uv);
  let g = sampleAt(uv + x);
  let j = sampleAt(uv + y);

  if (all(geometry.zw == vec2f(1.0))) {
    let mn = min(f.g, min(min(b.g, j.g), min(e.g, g.g)));
    let mx = max(f.g, max(max(b.g, j.g), max(e.g, g.g)));
    let w = params.grading.x * sqrt(clamp(min(mn, 1.0 - mx) / max(mx, 0.001), 0.0, 1.0));
    return (f + w * (b + e + g + j)) / (1.0 + 4.0 * w);
  }

  let c = sampleAt(uv + x - y);
  let h = sampleAt(uv + 2.0 * x);
  let i = sampleAt(uv - x + y);
  let k = sampleAt(uv + x + y);
  let l = sampleAt(uv + 2.0 * x + y);
  let n = sampleAt(uv + 2.0 * y);
  let o = sampleAt(uv + x + 2.0 * y);

  let center = vec4f(f.g, g.g, j.g, k.g);
  let outerX = vec4f(e.g, h.g, i.g, l.g);
  let outerY = vec4f(b.g, c.g, n.g, o.g);
  let mn = min(min(center, center.yxwz), min(center.zwxy, min(outerX, outerY)));
  let mx = max(max(center, center.yxwz), max(center.zwxy, max(outerX, outerY)));
  let w = params.grading.x * sqrt(saturate(min(mn, 1.0 - mx) / max(mx, vec4f(0.001))));
  let p = fract(pos);
  let q = vec4f(1.0 - p.x, p.x, 1.0 - p.x, p.x) * vec4f(1.0 - p.y, 1.0 - p.y, p.y, p.y)
        / (1.0 / 32.0 + mx - mn);
  let edge = q * w;
  let mid = q + edge.yxwz + edge.zwxy;
  let sum = f * mid.x + g * mid.y + j * mid.z + k * mid.w
          + (b + e) * edge.x + (c + h) * edge.y + (i + n) * edge.z + (l + o) * edge.w;
  return sum / dot(q + 4.0 * edge, vec4f(1.0));
}

@fragment
fn fragment(@builtin(position) pixel: vec4f) -> @location(0) vec4f {
  let grading = params.grading;
  var color = saturate(sharpen(pixel.xy));
  if (any(grading.yzw != vec3f(1.0))) {
    let luma = dot(color, vec3f(0.2126, 0.7152, 0.0722));
    color = mix(vec3f(luma), color, grading.y) * grading.z;
    color = (color - 0.5) * grading.w + 0.5;
  }
  return vec4f(color, 1.0);
}
