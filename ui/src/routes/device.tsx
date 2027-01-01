import { lazy, useCallback, useEffect, useMemo } from "react";
import { useLoaderData, useLocation, useNavigate, useOutlet } from "react-router";
import { FocusTrap } from "focus-trap-react";
import { motion, AnimatePresence } from "framer-motion";

import { cx } from "@/cva.config";
import type { Device } from "@/api";
import { useUiStore } from "@hooks/stores";
import WebRTCVideo from "@components/WebRTCVideo";
import Header from "@components/Header";
const ConnectionStatsSidebar = lazy(() => import("@components/sidebar/connectionStats"));
const Terminal = lazy(() => import("@components/Terminal"));
import Modal from "@components/Modal";
import {
  ConnectionFailedOverlay,
  LoadingConnectionOverlay,
  PeerConnectionDisconnectedOverlay,
} from "@components/VideoOverlay";
import { m } from "@localizations/messages.js";
import { useDeviceConnection } from "@hooks/useDeviceConnection";

export default function DeviceRoute() {
  const { authMode } = useLoaderData<Device>();
  const sidebarView = useUiStore(s => s.sidebarView);
  const disableVideoFocusTrap = useUiStore(s => s.disableVideoFocusTrap);
  const statusPopoverOpen = useUiStore(s => s.statusPopoverOpen);
  const terminalType = useUiStore(s => s.terminalType);
  const location = useLocation();
  const navigate = useNavigate();
  const {
    peerConnection,
    peerConnectionState,
    rpcDataChannel,
    loadingMessage,
    setupPeerConnection,
  } = useDeviceConnection();

  useEffect(() => () => useUiStore.setState({ sidebarView: null, terminalType: "none" }), []);

  // The other-session dialog needs access to setupPeerConnection.
  const outlet = useOutlet({ setupPeerConnection });
  const onModalClose = useCallback(() => {
    if (location.pathname !== "/other-session") navigate("/");
  }, [navigate, location.pathname]);

  const ConnectionStatusElement = useMemo(() => {
    if (location.pathname === "/other-session") return null;
    if (peerConnectionState === "connected" && rpcDataChannel) return null;
    if (peerConnectionState === "disconnected") return <PeerConnectionDisconnectedOverlay show />;
    if (peerConnectionState === "failed" || peerConnectionState === "closed")
      return <ConnectionFailedOverlay show setupPeerConnection={setupPeerConnection} />;
    return <LoadingConnectionOverlay show text={loadingMessage} />;
  }, [location.pathname, peerConnectionState, rpcDataChannel, setupPeerConnection, loadingMessage]);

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
            <WebRTCVideo hasConnectionIssues={!!ConnectionStatusElement} />
            <div
              style={{ animationDuration: "500ms" }}
              className="pointer-events-none absolute inset-0 flex animate-slideUpFade items-center justify-center p-4"
            >
              <div className="relative h-full max-h-[720px] w-full max-w-7xl rounded-md">
                {ConnectionStatusElement}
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
