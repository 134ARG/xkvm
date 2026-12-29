import { useEffect, useState } from "react";

import { JsonRpcResponse, useJsonRpc } from "@hooks/useJsonRpc";
import { CheckboxWithLabel } from "@components/Checkbox";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

interface PWMChip {
  path: string;
  channels: number;
}

interface VUChannelConfig {
  chip: string;
  channel: number;
  mode: "scale_100" | "full_range";
  source: "cpu" | "ram" | "gpu" | "cpu_temp" | "gpu_temp" | "net_tx" | "net_rx";
}

interface VUConfig {
  enabled: boolean;
  djMode: boolean;
  cpu: VUChannelConfig;
  ram: VUChannelConfig;
}

const emptyChannel: VUChannelConfig = { chip: "", channel: -1, mode: "scale_100", source: "cpu" };

export function VUSetting({ onEnabledChange }: { onEnabledChange: (enabled: boolean) => void }) {
  const { send, ready } = useJsonRpc();
  const [chips, setChips] = useState<PWMChip[]>([]);
  const [vuConfig, setVUConfig] = useState<VUConfig>({
    enabled: false,
    djMode: false,
    cpu: { ...emptyChannel },
    ram: { ...emptyChannel, source: "ram" },
  });
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!ready) return;
    send("getPWMChips", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) {
        notifications.error(
          m.vu_load_error({ error: String(resp.error.data || m.unknown_error()) }),
        );
        return;
      }
      setChips((resp.result as PWMChip[]) || []);
    });
    send("getVUConfig", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) {
        notifications.error(
          m.vu_load_error({ error: String(resp.error.data || m.unknown_error()) }),
        );
        return;
      }
      const cfg = resp.result as VUConfig;
      setVUConfig(cfg);
      onEnabledChange(cfg.enabled);
      setLoaded(true);
    });
  }, [ready, send, onEnabledChange]);

  const saveConfig = (updated: VUConfig) => {
    setSaving(true);
    send("setVUConfig", { vuConfig: updated }, (resp: JsonRpcResponse) => {
      setSaving(false);
      if ("error" in resp) {
        notifications.error(
          m.vu_save_error({ error: String(resp.error.data || m.unknown_error()) }),
        );
        return;
      }
      setVUConfig(updated);
      onEnabledChange(updated.enabled);
    });
  };

  const modeOptions = [
    { label: m.vu_mode_scale_100(), value: "scale_100" },
    { label: m.vu_mode_full_range(), value: "full_range" },
  ];

  const sourceOptions = [
    { label: m.vu_source_cpu(), value: "cpu" },
    { label: m.vu_source_ram(), value: "ram" },
    { label: m.vu_source_gpu(), value: "gpu" },
    { label: m.vu_source_cpu_temp(), value: "cpu_temp" },
    { label: m.vu_source_gpu_temp(), value: "gpu_temp" },
    { label: m.vu_source_tx(), value: "net_tx" },
    { label: m.vu_source_rx(), value: "net_rx" },
  ];

  return (
    <div className="space-y-4">
      <div className="h-px w-full bg-slate-800/10 dark:bg-slate-300/20" />
      <SettingsSectionHeader title={m.vu_title()} description={m.vu_description()} />
      <div className="flex flex-col items-start gap-3">
        <CheckboxWithLabel
          label={m.vu_enabled()}
          description={m.vu_enabled_description()}
          checked={vuConfig.enabled}
          disabled={!loaded || saving}
          onChange={e => saveConfig({ ...vuConfig, enabled: e.target.checked })}
        />
        <CheckboxWithLabel
          label={m.vu_dj_mode()}
          description={m.vu_dj_mode_description()}
          checked={vuConfig.djMode}
          disabled={!loaded || saving || !vuConfig.enabled}
          onChange={e => saveConfig({ ...vuConfig, djMode: e.target.checked })}
        />
      </div>
      {(["cpu", "ram"] as const).map((meter, index) => {
        const channel = vuConfig[meter];
        const chip = chips.find(c => c.path === channel.chip);
        const chipOptions = [
          { label: m.hardware_gpio_none(), value: "" },
          ...chips.map(c => ({ label: c.path, value: c.path })),
        ];
        // Keep a saved selection visible when its controller is unavailable.
        if (channel.chip && !chip) {
          chipOptions.push({ label: channel.chip, value: channel.chip });
        }
        const channelOptions = [
          { label: m.hardware_gpio_none(), value: "-1" },
          ...Array.from({ length: chip?.channels || 0 }, (_, i) => ({
            label: String(i),
            value: String(i),
          })),
        ];
        if (
          channel.channel >= 0 &&
          !channelOptions.some(c => c.value === String(channel.channel))
        ) {
          channelOptions.push({ label: String(channel.channel), value: String(channel.channel) });
        }
        const updateChannel = (updated: Partial<VUChannelConfig>) => {
          saveConfig({ ...vuConfig, [meter]: { ...channel, ...updated } });
        };

        return (
          <div key={meter} className="space-y-2">
            <h3 className="text-sm font-semibold">{m.vu_meter({ number: String(index + 1) })}</h3>
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
              <SelectMenuBasic
                label={m.vu_source()}
                options={sourceOptions}
                value={channel.source}
                disabled={!loaded || saving || vuConfig.djMode}
                onChange={e =>
                  updateChannel({ source: e.target.value as VUChannelConfig["source"] })
                }
              />
              <SelectMenuBasic
                label={m.vu_pwm_chip()}
                options={chipOptions}
                value={channel.chip}
                disabled={!loaded || saving}
                onChange={e => updateChannel({ chip: e.target.value, channel: -1 })}
              />
              <SelectMenuBasic
                label={m.vu_pwm_channel()}
                options={channelOptions}
                value={String(channel.channel)}
                disabled={!loaded || saving || !channel.chip}
                onChange={e => updateChannel({ channel: Number(e.target.value) })}
              />
              <SelectMenuBasic
                label={m.vu_mode()}
                options={modeOptions}
                value={channel.mode}
                disabled={!loaded || saving || vuConfig.djMode}
                onChange={e => updateChannel({ mode: e.target.value as VUChannelConfig["mode"] })}
              />
            </div>
          </div>
        );
      })}
      <p className="text-sm text-slate-700 dark:text-slate-300">{m.vu_mode_description()}</p>
    </div>
  );
}
