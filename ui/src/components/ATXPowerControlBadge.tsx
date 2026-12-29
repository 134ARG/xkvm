import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { LuHardDrive, LuPower, LuRotateCcw } from "react-icons/lu";

import { cx } from "@/cva.config";
import notifications from "@/notifications";
import { Button } from "@components/Button";
import { StatusPopover } from "@components/StatusPopover";
import { JsonRpcResponse, useJsonRpc } from "@hooks/useJsonRpc";
import { m } from "@localizations/messages.js";

const LONG_PRESS_DURATION = 3000;
const inactiveLed = "text-slate-300 dark:text-slate-600";

interface ATXState {
  power: boolean;
  hdd: boolean;
  atxStateAvailable: boolean;
}

function ATXStatusItem({ icon, label }: { icon: ReactNode; label: string }) {
  return (
    <span className="flex items-center gap-x-1 rounded-sm border border-slate-800/10 px-2 py-1 text-xs font-medium text-slate-900 dark:border-slate-300/20 dark:text-white">
      {icon}
      {label}
    </span>
  );
}

export function ATXPowerControlBadge() {
  const [atxState, setAtxState] = useState<ATXState | null>(null);
  const [isPowerPressed, setIsPowerPressed] = useState(false);
  const powerPressTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const didLongPress = useRef(false);

  const { send, ready } = useJsonRpc(resp => {
    if (resp.method === "atxState") setAtxState(resp.params as ATXState);
  });

  useEffect(() => {
    if (!ready) return;
    send("getATXState", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) {
        notifications.error(
          m.atx_power_control_get_state_error({ error: resp.error.data || m.unknown_error() }),
        );
        return;
      }
      setAtxState(resp.result as ATXState);
    });
  }, [ready, send]);

  const sendAction = useCallback(
    (action: "power-short" | "power-long" | "reset", actionLabel: string) => {
      send("setATXPowerAction", { action }, (resp: JsonRpcResponse) => {
        if ("error" in resp) {
          notifications.error(
            m.atx_power_control_send_action_error({
              action: actionLabel,
              error: resp.error.data || m.unknown_error(),
            }),
          );
        }
      });
    },
    [send],
  );

  const clearPowerTimer = useCallback(() => {
    if (!powerPressTimer.current) return;
    clearTimeout(powerPressTimer.current);
    powerPressTimer.current = null;
  }, []);

  const handlePowerPress = useCallback(
    (pressed: boolean) => {
      if (pressed) {
        if (powerPressTimer.current) return;
        didLongPress.current = false;
        setIsPowerPressed(true);
        powerPressTimer.current = setTimeout(() => {
          powerPressTimer.current = null;
          didLongPress.current = true;
          setIsPowerPressed(false);
          sendAction("power-long", m.atx_power_control_long_power_button());
        }, LONG_PRESS_DURATION);
        return;
      }

      if (!isPowerPressed && !powerPressTimer.current) return;
      clearPowerTimer();
      setIsPowerPressed(false);
      if (!didLongPress.current) {
        sendAction("power-short", m.atx_power_control_short_power_button());
      }
    },
    [clearPowerTimer, isPowerPressed, sendAction],
  );

  useEffect(() => clearPowerTimer, [clearPowerTimer]);

  const atxStateAvailable = atxState?.atxStateAvailable ?? false;
  const powerActive = atxStateAvailable && (atxState?.power ?? false);
  const hddActive = atxStateAvailable && (atxState?.hdd ?? false);
  const powerIcon = (
    <LuPower
      className={cx("size-3.5", powerActive ? "text-green-600" : inactiveLed)}
      strokeWidth={3}
    />
  );
  const hddIcon = (
    <LuHardDrive
      className={cx("size-3.5", hddActive ? "animate-pulse text-blue-500" : inactiveLed)}
      strokeWidth={3}
    />
  );

  return (
    <StatusPopover
      title={m.extensions_atx_power_control()}
      className="hidden md:block"
      panelClassName="w-[280px]"
      label={
        <>
          {powerIcon}
          {hddIcon}
        </>
      }
    >
      <div className="space-y-3 p-3">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-semibold text-slate-950 dark:text-white">
            {m.extensions_atx_power_control()}
          </h3>
          <span className="text-xs text-slate-500 dark:text-slate-400">
            {atxStateAvailable ? m.environment_metrics_live() : m.environment_metrics_unsupported()}
          </span>
        </div>
        <div className="grid grid-cols-2 gap-2 motion-safe:animate-fadeIn">
          <ATXStatusItem icon={powerIcon} label="PWR" />
          <ATXStatusItem icon={hddIcon} label="HDD" />
        </div>
        <div className="h-px bg-slate-800/10 dark:bg-slate-300/20" />
        <div className="flex items-center gap-x-2">
          <Button
            size="SM"
            theme="light"
            LeadingIcon={LuPower}
            text={
              atxStateAvailable
                ? powerActive
                  ? m.dc_power_control_power_off_button()
                  : m.dc_power_control_power_on_button()
                : m.atx_power_control_power_button()
            }
            onMouseDown={() => handlePowerPress(true)}
            onMouseUp={() => handlePowerPress(false)}
            onMouseLeave={() => handlePowerPress(false)}
            className={isPowerPressed ? "opacity-75" : ""}
          />
          <Button
            size="SM"
            theme="light"
            LeadingIcon={LuRotateCcw}
            text={m.atx_power_control_reset_button()}
            onClick={() => sendAction("reset", m.atx_power_control_reset_button())}
          />
        </div>
      </div>
    </StatusPopover>
  );
}
