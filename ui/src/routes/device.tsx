import { lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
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
  const { sidebarView, setSidebarView, disableVideoFocusTrap, statusPopoverOpen, terminalType } =
    useUiStore();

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
  const offerId = useRef(0);

  const [loadingMessage, setLoadingMessage] = useState(m.connecting_to_device());
  const failConnection = useCallback(
    (pc = useRTCStore.getState().peerConnection) => {
      if (pc !== useRTCStore.getState().peerConnection) return;
      setPeerConnectionState("failed");
      pc?.close();
    },
    [setPeerConnectionState],
  );

  // Cover the entire attempt, including a missing answer or RPC channel.
  useEffect(() => {
    if (!peerConnection || peerConnection.signalingState === "closed" || rpcDataChannel) return;
    const timeout = setTimeout(() => failConnection(peerConnection), 15000);
    return () => clearTimeout(timeout);
  }, [peerConnection, rpcDataChannel, failConnection]);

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

    setPeerConnection(pc);
    setPeerConnectionState(pc.connectionState);
    const current = () =>
      useRTCStore.getState().peerConnection === pc && pc.signalingState !== "closed";
    const signal = (type: string, data: unknown) => {
      if (current()) sendMessage(JSON.stringify({ type, id, data }), false);
    };

    pc.onconnectionstatechange = () => {
      if (!current()) return;
      if (pc.connectionState === "failed") failConnection(pc);
      else setPeerConnectionState(pc.connectionState);
    };
    pc.onicecandidate = ({ candidate }) => {
      if (candidate?.candidate) signal("new-ice-candidate", candidate);
    };
    pc.ontrack = event => {
      if (current()) setMediaStream(event.streams[0]);
    };

    try {
      setTransceiver(pc.addTransceiver("video", { direction: "recvonly" }));
      const rpc = pc.createDataChannel("rpc");
      rpc.onopen = () => {
        if (current()) setRpcDataChannel(rpc);
      };
      rpc.onclose = () => {
        if (current()) failConnection(pc);
      };

      const hid = pc.createDataChannel("hidrpc");
      hid.binaryType = "arraybuffer";
      hid.onopen = () => {
        if (current()) setRpcHidChannel(hid);
      };
      doRpcHidHandshake(hid, setRpcHidProtocolVersion);

      const unreliable = (ordered: boolean, publish: (channel: RTCDataChannel) => void) => {
        const label = ordered ? "hidrpc-unreliable-ordered" : "hidrpc-unreliable-nonordered";
        const channel = pc.createDataChannel(label, { ordered, maxRetransmits: 0 });
        channel.binaryType = "arraybuffer";
        channel.onopen = () => {
          if (current()) publish(channel);
        };
      };
      unreliable(true, setRpcHidUnreliableChannel);
      unreliable(false, setRpcHidUnreliableNonOrderedChannel);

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
  }, [
    failConnection,
    sendMessage,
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
      useUiStore.getState().setTerminalType("none");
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

    const hasConnectionFailed = ["failed", "closed"].includes(peerConnectionState ?? "");

    const isPeerConnectionLoading =
      ["connecting", "new"].includes(peerConnectionState ?? "") || peerConnection === null;

    const isDisconnected = peerConnectionState === "disconnected";

    if (peerConnectionState === "connected" && rpcDataChannel) return null;
    if (isDisconnected) {
      return <PeerConnectionDisconnectedOverlay show={true} />;
    }

    if (hasConnectionFailed)
      return <ConnectionFailedOverlay show={true} setupPeerConnection={setupPeerConnection} />;

    if (isPeerConnectionLoading || !rpcDataChannel) {
      return <LoadingConnectionOverlay show={true} text={loadingMessage} />;
    }

    return null;
  }, [
    location.pathname,
    isFailsafeMode,
    failsafeReason,
    peerConnectionState,
    peerConnection,
    setupPeerConnection,
    loadingMessage,
    rpcDataChannel,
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

      {terminalType !== "none" && peerConnection && rpcDataChannel?.readyState === "open" && (
        <Terminal
          key={terminalType}
          type={terminalType}
          peer={peerConnection}
          title={terminalType === "kvm" ? m.kvm_terminal() : m.serial_console()}
        />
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
