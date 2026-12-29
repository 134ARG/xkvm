import { useEffect, useState } from "react";

import { JsonRpcResponse, useJsonRpc } from "@hooks/useJsonRpc";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

interface VFDConfig {
  enabled: boolean;
  device_path: string;
  brightness: number;
  theme: "numeric" | "smart_trends" | "smart_numeric" | "dense" | "triple_bar" | "cpu" | "mika";
}

const defaultConfig: VFDConfig = {
  enabled: false,
  brightness: 63,
  device_path: "",
  theme: "numeric",
};

export function useVFDConfig() {
  const { send, ready } = useJsonRpc();
  const [config, setConfig] = useState(defaultConfig);
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!ready) return;
    send("getVFDConfig", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) return;
      setConfig(resp.result as VFDConfig);
      setLoaded(true);
    });
  }, [ready, send]);

  const saveConfig = (changes: Partial<VFDConfig>) => {
    const updated = { ...config, ...changes };
    // Keep the slider at the released value while the device saves it.
    if (changes.brightness !== undefined) setConfig(updated);
    setSaving(true);
    send("setVFDConfig", { vfdConfig: updated }, (resp: JsonRpcResponse) => {
      setSaving(false);
      if ("error" in resp) {
        if (changes.brightness !== undefined) setConfig(config);
        const error = String(resp.error.data || m.unknown_error());
        notifications.error(m.vfd_save_error({ error }));
        return;
      }
      setConfig(updated);
      if (changes.brightness !== undefined) return;
      notifications.success(
        changes.theme !== undefined ? m.vfd_theme_saved() : m.vfd_saved_restart(),
      );
    });
  };

  return { config, loaded: loaded && ready, saving, saveConfig };
}

export type VFDSettings = ReturnType<typeof useVFDConfig>;
