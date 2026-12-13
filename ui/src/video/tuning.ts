import { m } from "@localizations/messages.js";

export interface VideoTuning {
  video_quality_factor: number;
  video_rate_control: "cbr" | "vbr";
  video_gop: number;
  video_pacing_ms: number;
  video_playout_max_ms: number | null;
}

export interface Playout {
  offered: boolean;
  id?: number;
}

export interface VideoControls {
  activeCodec?: number;
  tuning: VideoTuning;
  playout: Playout;
}

export const defaults: VideoTuning = {
  video_quality_factor: 5000,
  video_rate_control: "vbr",
  video_gop: 30,
  video_pacing_ms: 0,
  video_playout_max_ms: null,
};

export function playoutStatus(playout: Playout) {
  if (playout.id) return "extmap ID " + playout.id;
  return playout.offered ? m.video_not_negotiated() : m.video_not_offered();
}

export function playoutValue(max: number | null) {
  if (max === null) return m.video_codec_auto();
  return max === 0 ? "0 ms" : "0–" + max + " ms";
}
