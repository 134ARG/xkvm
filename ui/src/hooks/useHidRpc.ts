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

// Called once on open. The peer may still be waiting for its control
// channel, so retry the handshake only while this is the current channel.
export function bindHidChannel(channel: RTCDataChannel) {
  useRTCStore.setState({ rpcHidChannel: channel, rpcHidProtocolVersion: null });
  const started = Date.now();
  const hello = new HandshakeMessage(HID_RPC_VERSION).marshal();
  let attempts = 0;
  let timer: number;
  function handshake() {
    const rtc = useRTCStore.getState();
    if (
      rtc.rpcHidChannel !== channel ||
      channel.readyState !== "open" ||
      rtc.rpcHidProtocolVersion !== null
    )
      return;
    if (attempts >= HANDSHAKE_MAX_ATTEMPTS || Date.now() - started > HANDSHAKE_TIMEOUT) {
      logger.error("HID handshake timed out");
      return;
    }
    attempts++;
    try {
      channel.send(hello as Uint8Array<ArrayBuffer>);
    } catch (error) {
      logger.warn("Failed to send HID handshake", error);
    }
    timer = window.setTimeout(handshake, 1000);
  }

  // One decoder per channel, independent of how many controls mount useKeyboard.
  const onMessage = (ev: MessageEvent) => {
    const rtc = useRTCStore.getState();
    if (rtc.rpcHidChannel !== channel || typeof ev.data === "string") return;
    let message: RpcMessage | undefined;
    try {
      message = unmarshalHidRpcMessage(new Uint8Array(ev.data));
    } catch (error) {
      logger.warn("Invalid HID reply", error);
      return;
    }
    if (!(message instanceof HandshakeMessage)) {
      if (rtc.hidRpcDisabled || rtc.rpcHidProtocolVersion === null) return;
      const hid = useHidStore.getState();
      if (message instanceof KeysDownStateMessage) hid.setKeysDownState(message.keysDownState);
      if (message instanceof KeyboardLedStateMessage)
        hid.setKeyboardLedState(message.keyboardLedState);
      if (message instanceof KeyboardMacroStateMessage && message.isPaste)
        hid.setPasteModeEnabled(message.state);
      return;
    }
    if (rtc.rpcHidProtocolVersion !== null) return;
    if (!message.version || message.version > HID_RPC_VERSION) {
      logger.error("Unsupported HID protocol version", message);
      return;
    }
    window.clearTimeout(timer);
    useRTCStore.setState({ rpcHidProtocolVersion: message.version });
  };

  channel.onmessage = onMessage;
  channel.onclose = () => {
    window.clearTimeout(timer);
    channel.onmessage = null;
    if (useRTCStore.getState().rpcHidChannel !== channel) return;
    useRTCStore.setState({ rpcHidProtocolVersion: null, rpcHidChannel: null });
    useHidStore.getState().setPasteModeEnabled(false);
  };
  handshake();
}

export function useHidRpc() {
  const rpcHidChannel = useRTCStore(s => s.rpcHidChannel);
  const rpcHidUnreliableChannel = useRTCStore(s => s.rpcHidUnreliableChannel);
  const rpcHidProtocolVersion = useRTCStore(s => s.rpcHidProtocolVersion);
  const hidRpcDisabled = useRTCStore(s => s.hidRpcDisabled);

  const rpcHidReady =
    !hidRpcDisabled && rpcHidChannel?.readyState === "open" && rpcHidProtocolVersion !== null;
  const rpcHidUnreliableReady = rpcHidReady && rpcHidUnreliableChannel?.readyState === "open";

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
