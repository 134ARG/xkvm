import { useEffect, useState } from "react";

import { JsonRpcResponse, useJsonRpc } from "@hooks/useJsonRpc";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

interface HostDisplayConfig {
  enabled: boolean;
  hostMetricsEnabled: boolean;
  devicePath: string;
  brightness?: number;
  theme: "numeric" | "smart_trends" | "smart_numeric" | "dense" | "triple_bar" | "cpu" | "mika";
  hostMetricsListenPort: number;
  hostMetricsTransport?: "usb" | "tcp";
}

const defaultConfig: HostDisplayConfig = {
  enabled: false,
  hostMetricsEnabled: false,
  devicePath: "",
  theme: "numeric",
  hostMetricsListenPort: 9101,
};

// The existing RPC saves the receiver and VFD together. Share its state so the
// two settings sections cannot overwrite each other's saved values.
export function useHostDisplayConfig(vuEnabled: boolean) {
  const { send } = useJsonRpc();
  const [config, setConfig] = useState(defaultConfig);
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    send("getVFDConfig", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) return;
      setConfig({ ...defaultConfig, ...((resp.result as Partial<HostDisplayConfig>) || {}) });
      setLoaded(true);
    });
  }, [send, vuEnabled]);

  const saveConfig = (
    changes: Partial<HostDisplayConfig>,
    section: "vfd" | "hostMetrics" = "vfd",
  ) => {
    const updated = { ...config, ...changes };
    if (updated.enabled || vuEnabled) updated.hostMetricsEnabled = true;
    // Keep the slider at the released value while the device saves it.
    if (changes.brightness !== undefined) setConfig(updated);
    setSaving(true);
    send("setVFDConfig", { vfdConfig: updated }, (resp: JsonRpcResponse) => {
      setSaving(false);
      if ("error" in resp) {
        if (changes.brightness !== undefined) setConfig(config);
        const error = String(resp.error.data || m.unknown_error());
        notifications.error(
          section === "hostMetrics"
            ? m.host_metrics_save_error({ error })
            : m.vfd_save_error({ error }),
        );
        return;
      }
      setConfig(updated);
      if (changes.brightness !== undefined) return;
      notifications.success(
        section === "hostMetrics"
          ? m.host_metrics_saved_restart()
          : changes.theme !== undefined
            ? m.vfd_theme_saved()
            : m.vfd_saved_restart(),
      );
    });
  };

  return { config, loaded, saving, saveConfig };
}

export type HostDisplaySettings = ReturnType<typeof useHostDisplayConfig>;
