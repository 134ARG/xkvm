export type VideoScaling = "fit" | "actual";

// Size the shared input surface, not just <video>. An oversized stream must
// still shrink to fit so the edges of the desktop remain reachable.
export function videoFrameSize(
  containerWidth: number,
  containerHeight: number,
  videoWidth: number,
  videoHeight: number,
  mode: VideoScaling,
  dpr: number,
) {
  const known = videoWidth > 0 && videoHeight > 0;
  const w = known ? videoWidth : 4;
  const h = known ? videoHeight : 3;
  const fit = Math.min(containerWidth / w, containerHeight / h);
  const scale = known && mode === "actual" ? Math.min(fit, 1 / (dpr || 1)) : fit;
  return { width: w * scale, height: h * scale };
}
