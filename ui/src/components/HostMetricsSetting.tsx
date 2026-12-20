import type { HostDisplaySettings } from "@hooks/useHostDisplayConfig";
import { CheckboxWithLabel } from "@components/Checkbox";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { InputFieldWithLabel } from "@components/InputField";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import { m } from "@localizations/messages.js";

export function HostMetricsSetting({
  settings,
  vuEnabled,
}: {
  settings: HostDisplaySettings;
  vuEnabled: boolean;
}) {
  const { config, loaded, saving, saveConfig } = settings;
  const required = config.enabled || vuEnabled;
  const enabled = config.hostMetricsEnabled || required;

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
            disabled={!loaded || saving || required}
            onChange={e => saveConfig({ hostMetricsEnabled: e.target.checked }, "hostMetrics")}
          />
        </div>
        {config.hostMetricsTransport && (
          <div className="space-y-2">
            <SelectMenuBasic
              label={m.host_metrics_transport()}
              value={config.hostMetricsTransport}
              disabled={!loaded || saving || !enabled}
              options={[
                { value: "usb", label: m.host_metrics_transport_usb() },
                { value: "tcp", label: m.host_metrics_transport_tcp() },
              ]}
              onChange={e =>
                saveConfig(
                  { hostMetricsTransport: e.target.value === "usb" ? "usb" : "tcp" },
                  "hostMetrics",
                )
              }
            />
            <p className="text-sm text-slate-700 dark:text-slate-300">
              {m.host_metrics_transport_description()}
            </p>
          </div>
        )}
        <div className="space-y-2">
          <InputFieldWithLabel
            key={config.hostMetricsListenPort}
            label={m.host_metrics_listen_port()}
            type="number"
            min={1}
            max={65535}
            defaultValue={config.hostMetricsListenPort}
            disabled={!loaded || saving || !enabled}
            onBlur={e => {
              const port = Number(e.target.value);
              if (port !== config.hostMetricsListenPort) {
                saveConfig({ hostMetricsListenPort: port }, "hostMetrics");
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
