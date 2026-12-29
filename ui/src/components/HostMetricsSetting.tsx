import { useEffect, useState } from "react";
import { useJsonRpc } from "@hooks/useJsonRpc";
import notifications from "@/notifications";
import { CheckboxWithLabel } from "@components/Checkbox";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { InputFieldWithLabel } from "@components/InputField";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import { m } from "@localizations/messages.js";

interface HostMetricsConfig {
  enabled: boolean;
  transport: "usb" | "tcp";
  listen_port: number;
}

export function HostMetricsSetting({ required }: { required: boolean }) {
  const { call, ready } = useJsonRpc();
  const [config, setConfig] = useState<HostMetricsConfig>();
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    call<HostMetricsConfig>("getHostMetricsConfig", {}, { signal: controller.signal })
      .then(setConfig)
      .catch(error => {
        if (!controller.signal.aborted)
          console.error("Failed to load host metrics settings", error);
      });
    return () => controller.abort();
  }, [call, ready]);

  if (!config) return null;
  const enabled = config.enabled || required;
  const disabled = !ready || saving;
  const saveConfig = async (changes: Partial<HostMetricsConfig>) => {
    const settings = { ...config, ...changes };
    setSaving(true);
    try {
      await call<void>("setHostMetricsConfig", { settings });
      setConfig(settings);
      notifications.success(m.host_metrics_saved_restart());
    } catch (error) {
      notifications.error(
        m.host_metrics_save_error({
          error: error instanceof Error ? error.message : String(error),
        }),
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="h-px w-full bg-slate-800/10 dark:bg-slate-300/20" />
      <SettingsSectionHeader
        title={m.host_metrics_title()}
        description={m.host_metrics_description()}
      />
      <div className="grid grid-cols-1 items-start gap-4 xs:grid-cols-2">
        <div className="col-span-full flex flex-col items-start">
          <CheckboxWithLabel
            label={m.host_metrics_enabled()}
            description={
              required
                ? m.host_metrics_required_description()
                : m.host_metrics_enabled_description()
            }
            checked={enabled}
            disabled={disabled || required}
            onChange={e => saveConfig({ enabled: e.target.checked })}
          />
        </div>
        <div className="space-y-2">
          <SelectMenuBasic
            label={m.host_metrics_transport()}
            value={config.transport}
            disabled={disabled || !enabled}
            options={[
              { value: "usb", label: m.host_metrics_transport_usb() },
              { value: "tcp", label: m.host_metrics_transport_tcp() },
            ]}
            onChange={e => saveConfig({ transport: e.target.value === "usb" ? "usb" : "tcp" })}
          />
          <p className="text-sm text-slate-700 dark:text-slate-300">
            {m.host_metrics_transport_description()}
          </p>
        </div>
        <div className="space-y-2">
          <InputFieldWithLabel
            key={config.listen_port}
            label={m.host_metrics_listen_port()}
            type="number"
            min={1}
            max={65535}
            defaultValue={config.listen_port}
            disabled={disabled || !enabled}
            onBlur={e => {
              const port = Number(e.target.value);
              if (port !== config.listen_port) {
                saveConfig({ listen_port: port });
              }
            }}
          />
          <p className="text-sm text-slate-700 dark:text-slate-300">
            {m.host_metrics_listen_port_description()}
          </p>
        </div>
      </div>
    </div>
  );
}
