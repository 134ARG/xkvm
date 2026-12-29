import { lazy, useCallback, useEffect, useMemo, useState } from "react";
import { useLoaderData, useLocation, useNavigate, useOutlet } from "react-router";
import { FocusTrap } from "focus-trap-react";
import { motion, AnimatePresence } from "framer-motion";
import useWebSocket from "react-use-websocket";

import { cx } from "@/cva.config";
import { addRemoteCandidate, applyRemoteDescription } from "@/utils/remoteIce";
import { applyBufferTarget } from "@/video/buffer";
import api, { type Device } from "@/api";
import {
  KeyboardLedState,
  KeysDownState,
  NetworkState,
  USBStates,
  useHidStore,
  useNetworkStateStore,
  useRTCStore,
  useSettingsStore,
  useUiStore,
  useVideoStore,
  VideoState,
  useFailsafeModeStore,
} from "@hooks/stores";
import { JsonRpcRequest, JsonRpcResponse, RpcMethodNotFound, useJsonRpc } from "@hooks/useJsonRpc";
import WebRTCVideo from "@components/WebRTCVideo";
import Header from "@components/Header";
const ConnectionStatsSidebar = lazy(() => import("@components/sidebar/connectionStats"));
const Terminal = lazy(() => import("@components/Terminal"));
import Modal from "@components/Modal";
import { FailSafeModeOverlay } from "@components/FailSafeModeOverlay";
import {
  ConnectionFailedOverlay,
  LoadingConnectionOverlay,
  PeerConnectionDisconnectedOverlay,
} from "@components/VideoOverlay";
import { m } from "@localizations/messages.js";
import { doRpcHidHandshake, useHidRpc } from "@hooks/useHidRpc";
import useKeyboard from "@hooks/useKeyboard";
import { registerTestHandlers, cleanupTestHooks } from "@/test/testHooks";

export default function DeviceRoute() {
  const { authMode } = useLoaderData<Device>();
  const { sidebarView, setSidebarView, disableVideoFocusTrap, statusPopoverOpen } = useUiStore();

  const {
    peerConnection,
    setPeerConnection,
    peerConnectionState,
    setPeerConnectionState,
    setMediaStream,
    setRpcDataChannel,
    rpcDataChannel,
    transceiver,
    setTransceiver,
    setRpcHidChannel,
    setRpcHidUnreliableNonOrderedChannel,
    setRpcHidUnreliableChannel,
    setRpcHidProtocolVersion,
  } = useRTCStore();

  const lowLatency = useSettingsStore(state => state.videoLowLatency);
  useEffect(() => {
    if (!transceiver || peerConnectionState !== "connected") return;
    const bufferStatus = applyBufferTarget(transceiver.receiver, lowLatency);
    useRTCStore.setState({ bufferStatus });
  }, [transceiver, peerConnectionState, lowLatency]);

  const location = useLocation();
  const [connectionFailed, setConnectionFailed] = useState(false);

  const [loadingMessage, setLoadingMessage] = useState(m.connecting_to_device());
  const cleanupAndStopReconnecting = useCallback(
    function cleanupAndStopReconnecting(pc = useRTCStore.getState().peerConnection) {
      if (pc !== useRTCStore.getState().peerConnection) return;
      console.log("Closing peer connection");

      setConnectionFailed(true);
      if (pc) setPeerConnectionState(pc.connectionState);
      pc?.close();
    },
    [setPeerConnectionState],
  );

  const setRemoteSessionDescription = useCallback(
    async function setRemoteSessionDescription(
      pc: RTCPeerConnection,
      remoteDescription: RTCSessionDescriptionInit,
    ) {
      setLoadingMessage(m.setting_remote_description());

      try {
        await applyRemoteDescription(pc, remoteDescription);
        if (pc !== useRTCStore.getState().peerConnection || pc.signalingState === "closed") return;
        setLoadingMessage(m.establishing_secure_connection());
      } catch (error) {
        console.error("[setRemoteSessionDescription] Failed to set remote description:", error);
        cleanupAndStopReconnecting(pc);
        return;
      }

      let attempts = 0;
      const checkInterval = setInterval(() => {
        if (pc !== useRTCStore.getState().peerConnection || pc.signalingState === "closed") {
          clearInterval(checkInterval);
          return;
        }
        attempts++;

        // When vivaldi has disabled "Broadcast IP for Best WebRTC Performance", this never connects
        if (pc.sctp?.state === "connected") {
          console.log("[setRemoteSessionDescription] Remote description set");
          clearInterval(checkInterval);
          setLoadingMessage(m.connection_established());
        } else if (attempts >= 10) {
          console.warn(
            "[setRemoteSessionDescription] Failed to establish connection after 10 attempts",
            {
              connectionState: pc.connectionState,
              iceConnectionState: pc.iceConnectionState,
            },
          );
          cleanupAndStopReconnecting(pc);
          clearInterval(checkInterval);
        } else {
          console.log("[setRemoteSessionDescription] Waiting for connection, state:", {
            connectionState: pc.connectionState,
            iceConnectionState: pc.iceConnectionState,
          });
        }
      }, 1000);
    },
    [cleanupAndStopReconnecting],
  );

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
      cleanupAndStopReconnecting();
    },

    onClose(event: WebSocketEventMap["close"]) {
      console.debug("[Websocket] onClose", event);
      // We don't want to close everything down, we wait for the reconnect to stop instead
    },

    onError(event: WebSocketEventMap["error"]) {
      console.error("[Websocket] onError", event);
      // We don't want to close everything down, we wait for the reconnect to stop instead
    },

    onOpen() {
      console.debug("[Websocket] onOpen");
    },
    onMessage(event: WebSocketEventMap["message"]) {
      if (event.data === "pong") return;

      const parsedMessage = JSON.parse(event.data);
      // Each connection, including a reconnect, starts with device metadata.
      if (parsedMessage.type === "device-metadata") {
        void setupPeerConnection();
        return;
      }

      // A fast answer can arrive before React renders the new peer.
      const pc = useRTCStore.getState().peerConnection;
      if (!pc || pc.signalingState === "closed") return;

      if (parsedMessage.type === "answer") {
        void setRemoteSessionDescription(pc, JSON.parse(atob(parsedMessage.data)));
      } else if (parsedMessage.type === "new-ice-candidate") {
        addRemoteCandidate(pc, parsedMessage.data);
      }
    },
  });

  const sendWebRTCSignal = useCallback(
    (type: string, data: unknown) => {
      // Second argument tells the library not to queue the message, and send it once the connection is established again.
      // We have event handlers that handle the connection set up, so we don't need to queue the message.
      sendMessage(JSON.stringify({ type, data }), false);
    },
    [sendMessage],
  );

  const setupPeerConnection = useCallback(async () => {
    console.debug("[setupPeerConnection] Setting up peer connection");
    setConnectionFailed(false);
    setLoadingMessage(m.connecting_to_device());

    let pc: RTCPeerConnection;
    try {
      console.debug("[setupPeerConnection] Creating peer connection");
      setLoadingMessage(m.creating_peer_connection());
      pc = new RTCPeerConnection();

      setPeerConnectionState(pc.connectionState);
      console.debug("[setupPeerConnection] Peer connection created", pc);
      setLoadingMessage(m.setting_up_connection_to_device());
    } catch (e) {
      console.error(`[setupPeerConnection] Error creating peer connection: ${e}`);
      setTimeout(() => {
        cleanupAndStopReconnecting();
      }, 1000);
      return;
    }

    // Set up event listeners and data channels
    pc.onconnectionstatechange = () => {
      if (pc !== useRTCStore.getState().peerConnection) return;
      console.debug("[setupPeerConnection] Connection state changed", pc.connectionState);
      setPeerConnectionState(pc.connectionState);
    };

    pc.onnegotiationneeded = async () => {
      try {
        console.debug("[setupPeerConnection] Creating offer");

        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        if (pc !== useRTCStore.getState().peerConnection) return;
        const sd = btoa(JSON.stringify(pc.localDescription));
        sendWebRTCSignal("offer", { sd });
      } catch (e) {
        console.error(`[setupPeerConnection] Error creating offer: ${e}`, new Date().toISOString());
        cleanupAndStopReconnecting(pc);
      }
    };

    pc.onicecandidate = ({ candidate }) => {
      if (pc !== useRTCStore.getState().peerConnection || !candidate?.candidate) return;
      sendWebRTCSignal("new-ice-candidate", candidate);
    };

    pc.onicegatheringstatechange = event => {
      const pc = event.currentTarget as RTCPeerConnection;
      if (pc.iceGatheringState === "complete") {
        console.debug("ICE Gathering completed");
        setLoadingMessage(m.ice_gathering_completed());
      } else if (pc.iceGatheringState === "gathering") {
        console.debug("ICE Gathering Started");
        setLoadingMessage(m.gathering_ice_candidates());
      }
    };

    pc.ontrack = function (event) {
      setMediaStream(event.streams[0]);
    };

    setTransceiver(pc.addTransceiver("video", { direction: "recvonly" }));

    const rpcDataChannel = pc.createDataChannel("rpc");
    rpcDataChannel.onclose = () => console.log("rpcDataChannel has closed");
    rpcDataChannel.onerror = (ev: Event) =>
      console.error(`Error on DataChannel '${rpcDataChannel.label}': ${ev}`);
    rpcDataChannel.onopen = () => {
      if (useRTCStore.getState().peerConnection !== pc) return;
      setRpcDataChannel(rpcDataChannel);
    };

    const rpcHidChannel = pc.createDataChannel("hidrpc");
    rpcHidChannel.binaryType = "arraybuffer";
    rpcHidChannel.onclose = () => console.log("rpcHidChannel has closed");
    rpcHidChannel.onerror = (ev: Event) =>
      console.error(`Error on rpcHidChannel '${rpcHidChannel.label}': ${ev}`);
    rpcHidChannel.onopen = () => {
      if (useRTCStore.getState().peerConnection !== pc) return;
      setRpcHidChannel(rpcHidChannel);
    };
    doRpcHidHandshake(rpcHidChannel, setRpcHidProtocolVersion);

    const rpcHidUnreliableChannel = pc.createDataChannel("hidrpc-unreliable-ordered", {
      ordered: true,
      maxRetransmits: 0,
    });
    rpcHidUnreliableChannel.binaryType = "arraybuffer";
    rpcHidUnreliableChannel.onclose = () => console.log("rpcHidUnreliableChannel has closed");
    rpcHidUnreliableChannel.onerror = (ev: Event) =>
      console.error(`Error on rpcHidUnreliableChannel '${rpcHidUnreliableChannel.label}': ${ev}`);
    rpcHidUnreliableChannel.onopen = () => {
      if (useRTCStore.getState().peerConnection !== pc) return;
      setRpcHidUnreliableChannel(rpcHidUnreliableChannel);
    };

    const rpcHidUnreliableNonOrderedChannel = pc.createDataChannel("hidrpc-unreliable-nonordered", {
      ordered: false,
      maxRetransmits: 0,
    });
    rpcHidUnreliableNonOrderedChannel.binaryType = "arraybuffer";
    rpcHidUnreliableNonOrderedChannel.onclose = () =>
      console.log("rpcHidUnreliableNonOrderedChannel has closed");
    rpcHidUnreliableNonOrderedChannel.onerror = (ev: Event) =>
      console.error(
        `Error on rpcHidUnreliableNonOrderedChannel '${rpcHidUnreliableNonOrderedChannel.label}': ${ev}`,
      );
    rpcHidUnreliableNonOrderedChannel.onopen = () => {
      if (useRTCStore.getState().peerConnection !== pc) return;
      setRpcHidUnreliableNonOrderedChannel(rpcHidUnreliableNonOrderedChannel);
    };

    setPeerConnection(pc);
  }, [
    cleanupAndStopReconnecting,
    sendWebRTCSignal,
    setMediaStream,
    setPeerConnection,
    setPeerConnectionState,
    setRpcDataChannel,
    setRpcHidChannel,
    setRpcHidUnreliableNonOrderedChannel,
    setRpcHidUnreliableChannel,
    setRpcHidProtocolVersion,
    setTransceiver,
  ]);

  useEffect(() => {
    if (peerConnectionState === "failed") {
      console.warn("Connection failed, closing peer connection");
      cleanupAndStopReconnecting(peerConnection);
    }
  }, [peerConnection, peerConnectionState, cleanupAndStopReconnecting]);

  // Cleanup effect
  const { clearInboundRtpStats, clearCandidatePairStats } = useRTCStore();

  useEffect(() => {
    return () => {
      peerConnection?.close();
    };
  }, [peerConnection]);

  // For some reason, we have to have this unmount separate from the cleanup effect above
  useEffect(() => {
    return () => {
      clearInboundRtpStats();
      clearCandidatePairStats();
      setSidebarView(null);
      setPeerConnection(null);
      setRpcDataChannel(null);
    };
  }, [
    clearCandidatePairStats,
    clearInboundRtpStats,
    setPeerConnection,
    setSidebarView,
    setRpcDataChannel,
  ]);

  const { setNetworkState } = useNetworkStateStore();
  const { setHdmiState } = useVideoStore();
  const setKeyboardLedState = useHidStore(s => s.setKeyboardLedState);
  const setKeysDownState = useHidStore(s => s.setKeysDownState);
  const setUsbState = useHidStore(s => s.setUsbState);
  const setHidRpcDisabled = useRTCStore(state => state.setHidRpcDisabled);
  const { setFailsafeMode } = useFailsafeModeStore();

  // Keyboard handler for E2E tests
  const { handleKeyPress } = useKeyboard();

  // Mouse handler for E2E tests
  const { reportAbsMouseEvent, rpcHidReady } = useHidRpc();

  const navigate = useNavigate();

  function onJsonRpcRequest(resp: JsonRpcRequest) {
    if (resp.method === "otherSessionConnected") {
      navigate("/other-session");
    }

    if (resp.method === "usbState") {
      const usbState = resp.params as unknown as USBStates;
      console.debug("Setting USB state", usbState);
      setUsbState(usbState);
    }

    if (resp.method === "videoInputState") {
      const hdmiState = resp.params as Parameters<VideoState["setHdmiState"]>[0];
      console.debug("Setting HDMI state", hdmiState);
      setHdmiState(hdmiState);
    }

    if (resp.method === "networkState") {
      console.debug("Setting network state", resp.params);
      setNetworkState(resp.params as NetworkState);
    }

    if (resp.method === "keyboardLedState") {
      const ledState = resp.params as KeyboardLedState;
      console.debug("Setting keyboard led state", ledState);
      setKeyboardLedState(ledState);
    }

    if (resp.method === "keysDownState") {
      const downState = resp.params as KeysDownState;
      console.debug("Setting key down state:", downState);
      setKeysDownState(downState);
    }

    if (resp.method === "failsafeMode") {
      const { active, reason } = resp.params as { active: boolean; reason: string };
      console.debug("Setting failsafe mode", { active, reason });
      setFailsafeMode(active, reason);
    }
  }

  const { send } = useJsonRpc(onJsonRpcRequest);

  // Mouse movement handler for E2E tests (needs send from useJsonRpc)
  const handleAbsMouseMove = useCallback(
    (x: number, y: number, buttons: number) => {
      if (rpcHidReady) {
        reportAbsMouseEvent(x, y, buttons);
      } else {
        send("absMouseReport", { x, y, buttons });
      }
    },
    [reportAbsMouseEvent, rpcHidReady, send],
  );

  // Register E2E test hooks
  useEffect(() => {
    registerTestHandlers({
      handleKeyPress,
      handleAbsMouseMove,
      getKeyboardLedState: () => useHidStore.getState().keyboardLedState,
      getKeysDownState: () => useHidStore.getState().keysDownState,
      getPeerConnectionState: () => useRTCStore.getState().peerConnectionState,
      getRpcHidProtocolVersion: () => useRTCStore.getState().rpcHidProtocolVersion,
      getMediaStream: () => useRTCStore.getState().mediaStream,
      getHdmiState: () => useVideoStore.getState().hdmiState,
      getVideoElement: () => useVideoStore.getState().videoElement,
    });
    return cleanupTestHooks;
  }, [handleKeyPress, handleAbsMouseMove]);

  useEffect(() => {
    if (rpcDataChannel?.readyState !== "open") return;
    console.log("Requesting video state");
    send("getVideoState", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) return;
      const hdmiState = resp.result as Parameters<VideoState["setHdmiState"]>[0];
      console.debug("Setting HDMI state", hdmiState);
      setHdmiState(hdmiState);
    });
  }, [rpcDataChannel?.readyState, send, setHdmiState]);

  // request keyboard led state from the device
  useEffect(() => {
    if (rpcDataChannel?.readyState !== "open") return;
    console.log("Requesting keyboard led state");

    send("getKeyboardLedState", {}, (resp: JsonRpcResponse) => {
      if (useRTCStore.getState().rpcDataChannel !== rpcDataChannel) return;
      if ("error" in resp) {
        console.error("Failed to get keyboard led state", resp.error);
        return;
      } else {
        const ledState = resp.result as KeyboardLedState;
        console.debug("Keyboard led state: ", ledState);
        setKeyboardLedState(ledState);
      }
    });
  }, [rpcDataChannel, send, setKeyboardLedState]);

  // request keyboard key down state from the device
  useEffect(() => {
    if (rpcDataChannel?.readyState !== "open") return;
    console.log("Requesting keys down state");

    send("getKeyDownState", {}, (resp: JsonRpcResponse) => {
      if (useRTCStore.getState().rpcDataChannel !== rpcDataChannel) return;
      if ("error" in resp) {
        // -32601 means the method is not supported
        if (resp.error.code === RpcMethodNotFound) {
          // if we don't support key down state, we know key press is also not available
          console.warn("Failed to get key down state, switching to old-school", resp.error);
          setHidRpcDisabled(true);
        } else {
          console.error("Failed to get key down state", resp.error);
        }
      } else {
        const downState = resp.result as KeysDownState;
        console.debug("Keyboard key down state", downState);
        setKeysDownState(downState);
      }
    });
  }, [rpcDataChannel, send, setKeysDownState, setHidRpcDisabled]);

  const [kvmTerminal, setKvmTerminal] = useState<RTCDataChannel | null>(null);
  const [serialConsole, setSerialConsole] = useState<RTCDataChannel | null>(null);

  useEffect(() => {
    if (!peerConnection) return;
    if (!kvmTerminal) {
      setKvmTerminal(peerConnection.createDataChannel("terminal"));
    }

    if (!serialConsole) {
      setSerialConsole(peerConnection.createDataChannel("serial"));
    }
  }, [kvmTerminal, peerConnection, serialConsole]);

  // The other-session dialog needs access to setupPeerConnection.
  const outlet = useOutlet({ setupPeerConnection });
  const onModalClose = useCallback(() => {
    if (location.pathname !== "/other-session") navigate("/");
  }, [navigate, location.pathname]);

  const { isFailsafeMode, reason: failsafeReason } = useFailsafeModeStore();

  const ConnectionStatusElement = useMemo(() => {
    const isOtherSession = location.pathname.includes("other-session");
    if (isOtherSession) return null;

    if (isFailsafeMode && failsafeReason) {
      return <FailSafeModeOverlay reason={failsafeReason} />;
    }

    const hasConnectionFailed =
      connectionFailed || ["failed", "closed"].includes(peerConnectionState ?? "");

    const isPeerConnectionLoading =
      ["connecting", "new"].includes(peerConnectionState ?? "") || peerConnection === null;

    const isDisconnected = peerConnectionState === "disconnected";

    if (peerConnectionState === "connected") return null;
    if (isDisconnected) {
      return <PeerConnectionDisconnectedOverlay show={true} />;
    }

    if (hasConnectionFailed)
      return <ConnectionFailedOverlay show={true} setupPeerConnection={setupPeerConnection} />;

    if (isPeerConnectionLoading) {
      return <LoadingConnectionOverlay show={true} text={loadingMessage} />;
    }

    return null;
  }, [
    location.pathname,
    isFailsafeMode,
    failsafeReason,
    connectionFailed,
    peerConnectionState,
    peerConnection,
    setupPeerConnection,
    loadingMessage,
  ]);

  return (
    <>
      <div className="relative h-full">
        <FocusTrap
          paused={outlet !== null || disableVideoFocusTrap || statusPopoverOpen}
          focusTrapOptions={{
            allowOutsideClick: true,
            // A delayed refocus after one popover closes can dismiss the next one.
            delayInitialFocus: false,
            escapeDeactivates: false,
            fallbackFocus: "#videoFocusTrap",
          }}
        >
          <div className="absolute top-0">
            <button className="absolute top-0" tabIndex={-1} id="videoFocusTrap" />
          </div>
        </FocusTrap>

        <div className="grid h-full grid-rows-(--grid-headerBody) select-none">
          <Header isLoggedIn={authMode === "password"} />

          <div className="relative flex h-full w-full overflow-hidden">
            {isFailsafeMode && failsafeReason === "video" ? null : (
              <WebRTCVideo hasConnectionIssues={!!ConnectionStatusElement} />
            )}
            <div
              style={{ animationDuration: "500ms" }}
              className="pointer-events-none absolute inset-0 flex animate-slideUpFade items-center justify-center p-4"
            >
              <div className="relative h-full max-h-[720px] w-full max-w-7xl rounded-md">
                {isFailsafeMode && failsafeReason ? (
                  <FailSafeModeOverlay reason={failsafeReason} />
                ) : (
                  !!ConnectionStatusElement && ConnectionStatusElement
                )}
              </div>
            </div>
            <SidebarContainer sidebarView={sidebarView} />
          </div>
        </div>
      </div>

      <div
        className="z-50"
        role="form"
        onClick={e => e.stopPropagation()}
        onMouseUp={e => e.stopPropagation()}
        onMouseDown={e => e.stopPropagation()}
        onKeyUp={e => e.stopPropagation()}
        onKeyDown={e => {
          e.stopPropagation();
          if (e.key === "Escape") navigate("/");
        }}
      >
        <Modal open={outlet !== null} onClose={onModalClose}>
          {outlet}
        </Modal>
      </div>

      {kvmTerminal && <Terminal type="kvm" dataChannel={kvmTerminal} title={m.kvm_terminal()} />}

      {serialConsole && (
        <Terminal type="serial" dataChannel={serialConsole} title={m.serial_console()} />
      )}
    </>
  );
}

interface SidebarContainerProps {
  readonly sidebarView: string | null;
}

function SidebarContainer(props: SidebarContainerProps) {
  const { sidebarView } = props;
  return (
    <div
      className={cx(
        "flex shrink-0 border-l border-l-slate-800/20 transition-all duration-500 ease-in-out dark:border-l-slate-300/20",
        { "border-x-transparent": !sidebarView },
      )}
      style={{ width: sidebarView ? "493px" : 0 }}
    >
      <div className="relative w-[493px] shrink-0">
        <AnimatePresence>
          {sidebarView === "connection-stats" && (
            <motion.div
              className="absolute inset-0"
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{
                duration: 0.5,
                ease: "easeInOut",
              }}
            >
              <ConnectionStatsSidebar />
            </motion.div>
          )}
        </AnimatePresence>
      </div>
    </div>
  );
}
