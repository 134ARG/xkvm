import { m } from "@localizations/messages.js";

import type { Timing } from "./timing";

export interface VideoTuning {
  video_codec: number;
  video_performance_mode: boolean;
  video_max_reencode: number;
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
  clock?: {
    available: boolean;
    currentHz?: number;
    minimumHz?: number;
    maximumHz?: number;
    failed?: boolean;
  };
  tuning: VideoTuning;
  playout: Playout;
}

interface Distribution extends Timing {
  max: number;
  count: number;
}

export interface Pipeline {
  frames: number;
  maxReencode?: number;
  queue?: Distribution;
  encode?: Distribution;
  ipc?: Distribution;
  send?: Distribution;
  inputInterval?: Distribution;
  outputInterval?: Distribution;
  sendInterval?: Distribution;
  packets: Distribution;
  bytes: Distribution;
  idr?: Distribution;
  inter?: Distribution;
  lastIdrBytes?: number;
  peakBytes: number;
  kbps?: number;
}

export interface SenderState extends VideoControls {
  pipeline?: Pipeline;
}

export function frequency(hz?: number) {
  return hz
    ? (hz / 1_000_000).toLocaleString(undefined, { maximumFractionDigits: 1 }) + " MHz"
    : "—";
}

export const defaults: VideoTuning = {
  video_codec: -1,
  video_performance_mode: true,
  video_max_reencode: 0,
  video_quality_factor: 5000,
  video_rate_control: "vbr",
  video_gop: 30,
  video_pacing_ms: 0,
  video_playout_max_ms: 0,
};

export function playoutStatus(playout: Playout) {
  if (playout.id) return "extmap ID " + playout.id;
  return playout.offered ? m.video_not_negotiated() : m.video_not_offered();
}

export function playoutValue(max: number | null) {
  if (max === null) return m.video_codec_auto();
  return max === 0 ? "0 ms" : "0–" + max + " ms";
}
