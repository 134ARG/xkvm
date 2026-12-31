import KeyboardAndMouseConnectedIcon from "@assets/keyboard-and-mouse-connected.png";
import type { USBStatus } from "@hooks/stores";
import { m } from "@localizations/messages.js";
import LoadingSpinner from "@components/LoadingSpinner";
import StatusCard from "@components/StatusCards";

function statusLabel(usb: USBStatus | null) {
  if (!usb) return m.host_events_unknown();
  if (usb.phase === "disabled") return m.usb_state_disabled();
  if (usb.phase === "reconfiguring") return m.usb_state_connecting();
  if (usb.phase === "faulted" || !usb.bound) return m.usb_state_faulted();
  switch (usb.host) {
    case "configured":
      return m.usb_state_connected();
    case "suspended":
      return m.usb_state_low_power_mode();
    case "not attached":
      return m.usb_state_disconnected();
    case "unknown":
      return m.host_events_unknown();
    default:
      return m.usb_state_connecting();
  }
}

export default function USBStateStatus({
  usb,
  peerConnectionState,
}: {
  usb: USBStatus | null;
  peerConnectionState?: RTCPeerConnectionState | null;
}) {
  const current = peerConnectionState === "connected" ? usb : null;
  const fault = current?.phase === "faulted" || (current?.phase === "ready" && !current.bound);
  const online =
    current?.phase === "ready" &&
    current.bound &&
    ["configured", "suspended"].includes(current.host);
  return (
    <div title={current?.error}>
      <StatusCard
        title={m.usb()}
        status={statusLabel(current)}
        icon={
          current?.phase === "reconfiguring"
            ? LoadingSpinner
            : ({ className }) => (
                <img className={className} src={KeyboardAndMouseConnectedIcon} alt="" />
              )
        }
        iconClassName={online ? "size-5" : "size-5 opacity-50 grayscale"}
        statusIndicatorClassName={
          fault
            ? "bg-red-500 border-red-600"
            : online
              ? "bg-green-500 border-green-600"
              : "bg-slate-300 border-slate-400"
        }
      />
    </div>
  );
}
