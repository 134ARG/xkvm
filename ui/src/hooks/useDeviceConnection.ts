import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import useWebSocket from "react-use-websocket";

import api from "@/api";
import { addRemoteCandidate, applyRemoteDescription } from "@/utils/remoteIce";
import { applyBufferTarget } from "@/video/buffer";
import { m } from "@localizations/messages.js";
import { rpc, useRTCStore, useSettingsStore } from "./stores";
import { bindHidChannel } from "./useHidRpc";

// Transfer all peer-owned state together, before close callbacks can fire.
function replacePeer(
  peerConnection: RTCPeerConnection | null,
  peerConnectionState = peerConnection?.connectionState ?? null,
) {
  const previous = useRTCStore.getState().peerConnection;
  useRTCStore.setState({ ...useRTCStore.getInitialState(), peerConnection, peerConnectionState });
  previous?.close();
}

function failConnection(pc = useRTCStore.getState().peerConnection) {
  if (pc === useRTCStore.getState().peerConnection) replacePeer(null, "failed");
}

export function useDeviceConnection() {
  const peerConnection = useRTCStore(s => s.peerConnection);
  const peerConnectionState = useRTCStore(s => s.peerConnectionState);
  const rpcDataChannel = useRTCStore(s => s.rpcDataChannel);
  const lowLatency = useSettingsStore(s => s.videoLowLatency);
  const location = useLocation();
  const navigate = useNavigate();
  const offerId = useRef(0);
  const [loadingMessage, setLoadingMessage] = useState(m.connecting_to_device());

  useEffect(() => () => replacePeer(null), []);
  useEffect(
    () =>
      rpc.subscribe(({ method }) => {
        if (method === "otherSessionConnected") navigate("/other-session");
      }),
    [navigate],
  );

  useEffect(() => {
    if (!peerConnection || peerConnectionState !== "connected") return;
    const receiver = peerConnection.getReceivers().find(r => r.track.kind === "video");
    if (receiver) useRTCStore.setState({ bufferStatus: applyBufferTarget(receiver, lowLatency) });
  }, [peerConnection, peerConnectionState, lowLatency]);

  // Cover the entire attempt, including a missing answer or RPC channel.
  useEffect(() => {
    if (!peerConnection || peerConnection.signalingState === "closed" || rpcDataChannel) return;
    const timeout = setTimeout(() => failConnection(peerConnection), 15000);
    return () => clearTimeout(timeout);
  }, [peerConnection, rpcDataChannel]);

  const reconnectInterval = (attempt: number) => {
    // Exponential backoff with a max of 10 seconds between attempts
    return Math.min(500 * 2 ** attempt, 10000);
  };

  const { sendMessage } = useWebSocket(api.signalingUrl(), {
    heartbeat: true,
    retryOnError: true,
    shouldReconnect: () => true,
    reconnectAttempts: 2000,
    reconnectInterval,
    onReconnectStop: (numAttempts: number) => {
      console.debug("Reconnect stopped after ", numAttempts, "attempts");
      if (!useRTCStore.getState().rpcDataChannel) failConnection();
    },

    onMessage(event: WebSocketEventMap["message"]) {
      if (event.data === "pong") return;

      const parsedMessage = JSON.parse(event.data);
      const { peerConnection: pc, rpcDataChannel: rpc } = useRTCStore.getState();
      if (parsedMessage.type === "device-metadata") {
        // Restoring signaling must not interrupt a working peer or steal
        // control back from the other-session dialog.
        if (
          location.pathname !== "/other-session" &&
          !(pc?.connectionState === "connected" && rpc?.readyState === "open")
        ) {
          void setupPeerConnection();
        }
        return;
      }
      if (
        !pc ||
        pc.signalingState === "closed" ||
        (parsedMessage.id != null && parsedMessage.id !== String(offerId.current))
      )
        return;
      if (parsedMessage.error) {
        console.error("WebRTC negotiation failed:", parsedMessage.error);
        failConnection(pc);
      } else if (parsedMessage.type === "answer") {
        setLoadingMessage(m.setting_remote_description());
        void (async () => {
          await applyRemoteDescription(pc, JSON.parse(atob(parsedMessage.data)));
        })().catch(error => {
          console.error("Failed to apply answer:", error);
          failConnection(pc);
        });
      } else if (parsedMessage.type === "new-ice-candidate") {
        addRemoteCandidate(pc, parsedMessage.data);
      }
    },
  });

  const setupPeerConnection = useCallback(async () => {
    const id = String(++offerId.current);
    setLoadingMessage(m.creating_peer_connection());
    let pc: RTCPeerConnection;
    try {
      pc = new RTCPeerConnection();
    } catch (error) {
      console.error("Creating peer connection:", error);
      failConnection();
      return;
    }

    replacePeer(pc);
    const current = () =>
      useRTCStore.getState().peerConnection === pc && pc.signalingState !== "closed";
    const signal = (type: string, data: unknown) => {
      if (current()) sendMessage(JSON.stringify({ type, id, data }), false);
    };

    pc.onconnectionstatechange = () => {
      if (!current()) return;
      if (pc.connectionState === "failed") failConnection(pc);
      else useRTCStore.setState({ peerConnectionState: pc.connectionState });
    };
    pc.onicecandidate = ({ candidate }) => {
      if (candidate?.candidate) signal("new-ice-candidate", candidate);
    };
    pc.ontrack = event => {
      if (current())
        useRTCStore.setState({ mediaStream: event.streams[0] ?? new MediaStream([event.track]) });
    };

    try {
      pc.addTransceiver("video", { direction: "recvonly" });
      const rpc = pc.createDataChannel("rpc");
      rpc.onopen = () => {
        if (current()) useRTCStore.setState({ rpcDataChannel: rpc });
      };
      rpc.onclose = () => {
        if (current()) failConnection(pc);
      };

      const hid = pc.createDataChannel("hidrpc");
      hid.binaryType = "arraybuffer";
      hid.onopen = () => {
        if (current()) bindHidChannel(hid);
      };

      // Only absolute movement can be dropped. Button changes stay reliable.
      const motion = pc.createDataChannel("hidrpc-unreliable-ordered", {
        ordered: true,
        maxRetransmits: 0,
      });
      motion.binaryType = "arraybuffer";
      motion.onopen = () => {
        if (current()) useRTCStore.setState({ rpcHidUnreliableChannel: motion });
      };

      motion.onclose = () => {
        if (current()) useRTCStore.setState({ rpcHidUnreliableChannel: null });
      };

      // Later terminal and upload channels share this SCTP transport.
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      if (!current()) return;
      signal("offer", { sd: btoa(JSON.stringify(pc.localDescription)) });
      setLoadingMessage(m.establishing_secure_connection());
    } catch (error) {
      console.error("Creating offer:", error);
      failConnection(pc);
    }
  }, [sendMessage]);

  return {
    peerConnection,
    peerConnectionState,
    rpcDataChannel,
    loadingMessage,
    setupPeerConnection,
  };
}
