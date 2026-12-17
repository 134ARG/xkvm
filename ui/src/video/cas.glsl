precision highp float;
uniform sampler2D video;
uniform vec4 geometry; // inverse source size, source / output size
uniform vec4 grading;  // CAS peak, saturation, brightness, contrast
uniform float outputHeight;

vec3 sampleAt(vec2 uv) {
  return texture2D(video, uv).rgb;
}

// Green-channel CAS, as in the original scaling shader. At 1:1 only the
// top-left weight survives, so the other seven texels aren't needed.
vec3 sharpen(vec2 pixel) {
  vec2 pos = pixel * geometry.zw - 0.5;
  vec2 uv = (floor(pos) + 0.5) * geometry.xy;
  vec2 x = vec2(geometry.x, 0.0);
  vec2 y = vec2(0.0, geometry.y);

  vec3 b = sampleAt(uv - y);
  vec3 e = sampleAt(uv - x);
  vec3 f = sampleAt(uv);
  vec3 g = sampleAt(uv + x);
  vec3 j = sampleAt(uv + y);

  if (geometry.zw == vec2(1.0)) {
    float mn = min(f.g, min(min(b.g, j.g), min(e.g, g.g)));
    float mx = max(f.g, max(max(b.g, j.g), max(e.g, g.g)));
    float w = grading.x * sqrt(clamp(min(mn, 1.0 - mx) / max(mx, 0.001), 0.0, 1.0));
    return (f + w * (b + e + g + j)) / (1.0 + 4.0 * w);
  }

  vec3 c = sampleAt(uv + x - y);
  vec3 h = sampleAt(uv + 2.0 * x);
  vec3 i = sampleAt(uv - x + y);
  vec3 k = sampleAt(uv + x + y);
  vec3 l = sampleAt(uv + 2.0 * x + y);
  vec3 n = sampleAt(uv + 2.0 * y);
  vec3 o = sampleAt(uv + x + 2.0 * y);

  // Four overlapping crosses centered on f, g, j, k respectively.
  vec4 center = vec4(f.g, g.g, j.g, k.g);
  vec4 outerX = vec4(e.g, h.g, i.g, l.g);
  vec4 outerY = vec4(b.g, c.g, n.g, o.g);
  vec4 mn = min(min(center, center.yxwz), min(center.zwxy, min(outerX, outerY)));
  vec4 mx = max(max(center, center.yxwz), max(center.zwxy, max(outerX, outerY)));
  vec4 w = grading.x * sqrt(clamp(min(mn, 1.0 - mx) / max(mx, 0.001), 0.0, 1.0));
  vec2 p = fract(pos);
  vec4 q = vec4(1.0 - p.x, p.x, 1.0 - p.x, p.x) * vec4(1.0 - p.y, 1.0 - p.y, p.y, p.y)
         / (1.0 / 32.0 + mx - mn);
  vec4 edge = q * w;
  vec4 mid = q + edge.yxwz + edge.zwxy;
  vec3 sum = f * mid.x + g * mid.y + j * mid.z + k * mid.w
           + (b + e) * edge.x + (c + h) * edge.y + (i + n) * edge.z + (l + o) * edge.w;
  return sum / dot(q + 4.0 * edge, vec4(1.0));
}

void main() {
  vec2 pixel = vec2(gl_FragCoord.x, outputHeight - gl_FragCoord.y);
  vec3 color = clamp(sharpen(pixel), 0.0, 1.0);
  if (grading.yzw != vec3(1.0)) {
    float luma = dot(color, vec3(0.2126, 0.7152, 0.0722));
    color = mix(vec3(luma), color, grading.y) * grading.z;
    color = (color - 0.5) * grading.w + 0.5;
  }
  gl_FragColor = vec4(color, 1.0);
}
