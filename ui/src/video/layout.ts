export type CasResolution = "source" | "display";

// The video, CAS overlay and input surface always share the same CSS box.
// Neither the sharpening resolution nor the monitor DPI changes this box.
export function videoFrameSize(
  containerWidth: number,
  containerHeight: number,
  videoWidth: number,
  videoHeight: number,
) {
  const known = videoWidth > 0 && videoHeight > 0;
  const w = known ? videoWidth : 4;
  const h = known ? videoHeight : 3;
  const scale = Math.min(containerWidth / w, containerHeight / h);
  return { width: w * scale, height: h * scale };
}
