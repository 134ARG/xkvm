// Durations are cumulative seconds, counts cumulative frames. A missing or
// reset counter is not evidence of zero latency.
export function receiverStats(
  previous: RTCInboundRtpStreamStats | undefined,
  current: RTCInboundRtpStreamStats,
  codec?: string,
) {
  const sameStream =
    previous?.id === current.id &&
    previous?.ssrc === current.ssrc &&
    previous?.codecId === current.codecId;
  const delta = (key: keyof RTCInboundRtpStreamStats) => {
    const a = previous?.[key];
    const b = current[key];
    if (!sameStream || typeof a !== "number" || typeof b !== "number" || b < a) return;
    return b - a;
  };

  const intervalMs = delta("timestamp");
  function fps(key: "framesReceived" | "framesDecoded" | "framesRendered") {
    const frames = delta(key);
    if (!intervalMs || frames == null || !Number.isFinite(frames / intervalMs)) return;
    return (frames * 1000) / intervalMs;
  }

  function averageMs(time: keyof RTCInboundRtpStreamStats, count: keyof RTCInboundRtpStreamStats) {
    const frames = delta(count);
    const seconds = delta(time);
    if (!frames || seconds == null || !Number.isFinite(seconds / frames)) return;
    return (seconds * 1000) / frames;
  }

  return {
    codec: codec?.replace(/^video\//i, ""),
    decoder: current.decoderImplementation,
    receivedFps: fps("framesReceived"),
    decodedFps: fps("framesDecoded"),
    renderedFps: fps("framesRendered"),
    width: current.frameWidth,
    height: current.frameHeight,
    jitter: current.jitter == null ? undefined : current.jitter * 1000,
    assembly: averageMs("totalAssemblyTime", "framesAssembledFromMultiplePackets"),
    processing: averageMs("totalProcessingDelay", "framesDecoded"),
    buffer: averageMs("jitterBufferDelay", "jitterBufferEmittedCount"),
    target: averageMs("jitterBufferTargetDelay", "jitterBufferEmittedCount"),
    minimum: averageMs("jitterBufferMinimumDelay", "jitterBufferEmittedCount"),
    decode: averageMs("totalDecodeTime", "framesDecoded"),
    drops: current.framesDropped,
    freezes: current.freezeCount,
    freezeSeconds: current.totalFreezesDuration,
    pli: current.pliCount,
    fir: current.firCount,
    nack: current.nackCount,
  };
}

export type ReceiverStats = ReturnType<typeof receiverStats>;
