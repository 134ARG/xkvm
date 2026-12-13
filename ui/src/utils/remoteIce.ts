// Pion starts gathering before the device finishes configuring video and sends
// its answer. Keep early candidates with their peer, never with the WebSocket
// (which is reused when the user retries).
const pending = new WeakMap<RTCPeerConnection, RTCIceCandidateInit[]>();

function submit(pc: RTCPeerConnection, candidate: RTCIceCandidateInit) {
  // One unusable interface must not prevent the remaining paths being tried.
  void pc.addIceCandidate(candidate).catch(error => {
    if (pc.signalingState !== "closed") console.warn("[WebRTC] ICE candidate rejected", error.name);
  });
}

export function addRemoteCandidate(pc: RTCPeerConnection, candidate: RTCIceCandidateInit) {
  if (pc.signalingState === "closed") return;
  const queue = pending.get(pc);
  if (queue) queue.push(candidate);
  else if (!pc.remoteDescription) pending.set(pc, [candidate]);
  else submit(pc, candidate);
}

export async function applyRemoteDescription(
  pc: RTCPeerConnection,
  description: RTCSessionDescriptionInit,
) {
  const queue = pending.get(pc) ?? [];
  pending.set(pc, queue);
  try {
    await pc.setRemoteDescription(description);
    if (pc.signalingState !== "closed") {
      for (const candidate of queue) submit(pc, candidate);
    }
  } finally {
    pending.delete(pc);
  }
}
