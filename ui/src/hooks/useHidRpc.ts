import { useCallback, useMemo } from "react";
import { Logger } from "tslog";

import { useHidStore, useRTCStore } from "@hooks/stores";

import {
  CancelKeyboardMacroReportMessage,
  HID_RPC_VERSION,
  HandshakeMessage,
  KeyboardLedStateMessage,
  KeyboardMacroStateMessage,
  KeysDownStateMessage,
  WheelReportMessage,
  KeyboardMacroStep,
  KeyboardMacroReportMessage,
  KeyboardReportMessage,
  KeypressKeepAliveMessage,
  KeypressReportMessage,
  MouseReportMessage,
  PointerReportMessage,
  RpcMessage,
  unmarshalHidRpcMessage,
} from "./hidRpc";

const KEEPALIVE_MESSAGE = new KeypressKeepAliveMessage();

// Shared by the video surface and input controls, scoped to the reliable channel.
const lastButtons = new WeakMap<RTCDataChannel, number>();

const HANDSHAKE_TIMEOUT = 30 * 1000; // 30 seconds
const HANDSHAKE_MAX_ATTEMPTS = 10;
const logger = new Logger({ name: "hidrpc" });

export function doRpcHidHandshake(
  rpcHidChannel: RTCDataChannel,
  setRpcHidProtocolVersion: (version: number | null) => void,
) {
  let attempts = 0;
  let lastConnectedTime: Date | undefined;
  let lastSendTime: Date | undefined;
  let handshakeCompleted = false;
  let handshakeInterval: ReturnType<typeof setInterval> | null = null;

  const shouldGiveUp = () => {
    if (attempts > HANDSHAKE_MAX_ATTEMPTS) {
      logger.error(`Failed to send handshake message after ${HANDSHAKE_MAX_ATTEMPTS} attempts`);
      return true;
    }

    const timeSinceConnected = lastConnectedTime ? Date.now() - lastConnectedTime.getTime() : 0;
    if (timeSinceConnected > HANDSHAKE_TIMEOUT) {
      logger.error(`Handshake timed out after ${timeSinceConnected}ms`);
      return true;
    }

    return false;
  };

  const sendHandshake = (initial: boolean) => {
    if (handshakeCompleted) return;

    attempts++;
    lastSendTime = new Date();

    if (!initial && shouldGiveUp()) {
      if (handshakeInterval) {
        clearInterval(handshakeInterval);
        handshakeInterval = null;
      }
      return;
    }

    let data: Uint8Array | undefined;
    try {
      const message = new HandshakeMessage(HID_RPC_VERSION);
      data = message.marshal();
    } catch (e) {
      logger.error("Failed to marshal message", e);
      return;
    }
    if (!data) return;
    rpcHidChannel.send(data as unknown as ArrayBuffer);

    if (initial) {
      handshakeInterval = setInterval(() => {
        sendHandshake(false);
      }, 1000);
    }
  };

  // One decoder per channel, independent of how many controls mount useKeyboard.
  const onMessage = (ev: MessageEvent) => {
    const rtc = useRTCStore.getState();
    if (rtc.rpcHidChannel !== rpcHidChannel || typeof ev.data === "string") return;
    let message: RpcMessage | undefined;
    try {
      message = unmarshalHidRpcMessage(new Uint8Array(ev.data));
    } catch (error) {
      logger.warn("Invalid HID reply", error);
      return;
    }
    if (!(message instanceof HandshakeMessage)) {
      if (rtc.hidRpcDisabled || !handshakeCompleted) return;
      const hid = useHidStore.getState();
      if (message instanceof KeysDownStateMessage) hid.setKeysDownState(message.keysDownState);
      if (message instanceof KeyboardLedStateMessage)
        hid.setKeyboardLedState(message.keyboardLedState);
      if (message instanceof KeyboardMacroStateMessage && message.isPaste)
        hid.setPasteModeEnabled(message.state);
      return;
    }
    if (handshakeCompleted) return;
    if (!message.version) {
      logger.error("Received handshake message without version", message);
      return;
    }

    if (message.version > HID_RPC_VERSION) {
      // we assume that the UI is always using the latest version of the HID RPC protocol
      // so we can't support this
      // TODO: use capabilities to determine rather than version number
      logger.error("Server is using a newer version than the client", message);
      return;
    }

    setRpcHidProtocolVersion(message.version);

    const timeUsed = lastSendTime ? Date.now() - lastSendTime.getTime() : 0;
    logger.info(
      `Handshake completed in ${timeUsed}ms after ${attempts} attempts (Version: ${message.version} / ${HID_RPC_VERSION})`,
    );

    lastButtons.delete(rpcHidChannel);
    resetHandshake({ completed: true });
  };

  const resetHandshake = ({
    lastConnectedTime: newLastConnectedTime,
    completed,
  }: {
    lastConnectedTime?: Date | undefined;
    completed?: boolean;
  }) => {
    if (newLastConnectedTime) lastConnectedTime = newLastConnectedTime;
    lastSendTime = undefined;
    attempts = 0;
    if (completed !== undefined) handshakeCompleted = completed;
    if (handshakeInterval) {
      clearInterval(handshakeInterval);
      handshakeInterval = null;
    }
  };

  const onConnected = () => {
    if (useRTCStore.getState().rpcHidChannel !== rpcHidChannel) return;
    const hid = useHidStore.getState();
    if (hid.isPasteInProgress) hid.setPasteModeEnabled(false);
    resetHandshake({ lastConnectedTime: new Date() });
    logger.info("Channel connected");

    rpcHidChannel.addEventListener("message", onMessage);
    sendHandshake(true);
  };

  const onClose = () => {
    resetHandshake({ lastConnectedTime: undefined, completed: false });

    logger.info("Channel closed");
    if (useRTCStore.getState().rpcHidChannel === rpcHidChannel) {
      setRpcHidProtocolVersion(null);
      useHidStore.getState().setPasteModeEnabled(false);
    }

    rpcHidChannel.removeEventListener("message", onMessage);
  };

  rpcHidChannel.addEventListener("open", onConnected);
  rpcHidChannel.addEventListener("close", onClose);

  // handle case where channel is already open when the hook is mounted
  if (rpcHidChannel.readyState === "open") {
    onConnected();
  }
}

export function useHidRpc() {
  const rpcHidChannel = useRTCStore(s => s.rpcHidChannel);
  const rpcHidUnreliableChannel = useRTCStore(s => s.rpcHidUnreliableChannel);
  const rpcHidProtocolVersion = useRTCStore(s => s.rpcHidProtocolVersion);
  const hidRpcDisabled = useRTCStore(s => s.hidRpcDisabled);

  const rpcHidReady = useMemo(() => {
    if (hidRpcDisabled) return false;
    return rpcHidChannel?.readyState === "open" && rpcHidProtocolVersion !== null;
  }, [rpcHidChannel, rpcHidProtocolVersion, hidRpcDisabled]);

  const rpcHidUnreliableReady = useMemo(() => {
    return rpcHidUnreliableChannel?.readyState === "open" && rpcHidProtocolVersion !== null;
  }, [rpcHidProtocolVersion, rpcHidUnreliableChannel?.readyState]);

  const rpcHidStatus = useMemo(() => {
    if (hidRpcDisabled) return "disabled";

    if (!rpcHidChannel) return "N/A";
    if (rpcHidChannel.readyState !== "open") return rpcHidChannel.readyState;
    if (!rpcHidProtocolVersion) return "handshaking";
    return `ready (v${rpcHidProtocolVersion}${rpcHidUnreliableReady ? "+u" : ""})`;
  }, [rpcHidChannel, rpcHidProtocolVersion, rpcHidUnreliableReady, hidRpcDisabled]);

  const sendMessage = useCallback(
    (message: RpcMessage, motionOnly = false) => {
      if (
        !rpcHidReady ||
        rpcHidChannel?.readyState !== "open" ||
        useRTCStore.getState().rpcHidChannel !== rpcHidChannel
      )
        return false;
      const channel =
        motionOnly && rpcHidUnreliableChannel?.readyState === "open"
          ? rpcHidUnreliableChannel
          : rpcHidChannel;
      try {
        channel.send(message.marshal() as Uint8Array<ArrayBuffer>);
        return true;
      } catch (error) {
        logger.warn("Failed to send HID message", error);
        return false;
      }
    },
    [rpcHidReady, rpcHidChannel, rpcHidUnreliableChannel],
  );

  const reportKeyboardEvent = useCallback(
    (keys: number[], modifier: number) => {
      sendMessage(new KeyboardReportMessage(keys, modifier));
    },
    [sendMessage],
  );

  const reportKeypressEvent = useCallback(
    (key: number, press: boolean) => {
      sendMessage(new KeypressReportMessage(key, press));
    },
    [sendMessage],
  );

  const reportAbsMouseEvent = useCallback(
    (x: number, y: number, buttons: number) => {
      if (!rpcHidChannel) return;
      const motionOnly = lastButtons.get(rpcHidChannel) === buttons;
      if (sendMessage(new PointerReportMessage(x, y, buttons), motionOnly))
        lastButtons.set(rpcHidChannel, buttons);
    },
    [sendMessage, rpcHidChannel],
  );

  const reportRelMouseEvent = useCallback(
    (dx: number, dy: number, buttons: number) => {
      if (rpcHidChannel) lastButtons.delete(rpcHidChannel);
      sendMessage(new MouseReportMessage(dx, dy, buttons));
    },
    [sendMessage, rpcHidChannel],
  );

  const reportWheelEvent = useCallback(
    (y: number, x: number) => {
      sendMessage(new WheelReportMessage(y, x));
    },
    [sendMessage],
  );

  const reportKeyboardMacroEvent = useCallback(
    (steps: KeyboardMacroStep[]) => {
      sendMessage(new KeyboardMacroReportMessage(false, steps.length, steps));
    },
    [sendMessage],
  );

  const cancelOngoingKeyboardMacro = useCallback(() => {
    sendMessage(new CancelKeyboardMacroReportMessage());
  }, [sendMessage]);

  const reportKeypressKeepAlive = useCallback(() => {
    sendMessage(KEEPALIVE_MESSAGE);
  }, [sendMessage]);

  return {
    reportKeyboardEvent,
    reportKeypressEvent,
    reportAbsMouseEvent,
    reportRelMouseEvent,
    reportWheelEvent,
    reportKeyboardMacroEvent,
    cancelOngoingKeyboardMacro,
    reportKeypressKeepAlive,
    rpcHidProtocolVersion,
    rpcHidReady,
    rpcHidStatus,
  };
}
