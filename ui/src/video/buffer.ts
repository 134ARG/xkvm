export type BufferStatus = "auto" | "requested" | "unsupported" | "rejected";

// A zero target requests minimal buffering. Only getStats tells us what
// the receiver actually did. null restores the WebView's adaptive default.
export function applyBufferTarget(receiver: RTCRtpReceiver, enabled: boolean): BufferStatus {
  if (!("jitterBufferTarget" in receiver)) return "unsupported";
  const target = enabled ? 0 : null;
  try {
    if (receiver.jitterBufferTarget !== target) receiver.jitterBufferTarget = target;
    if (receiver.jitterBufferTarget !== target) return "rejected";
    return enabled ? "requested" : "auto";
  } catch {
    return "rejected";
  }
}
