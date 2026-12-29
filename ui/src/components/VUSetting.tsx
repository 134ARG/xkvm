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

interface VUMeterConfig {
  chip: string;
  channel: number;
  mode: "scale_100" | "full_range";
  source: "cpu" | "ram" | "gpu" | "cpu_temp" | "gpu_temp" | "net_tx" | "net_rx";
}

interface VUConfig {
  enabled: boolean;
  dj_mode: boolean;
  meters: [VUMeterConfig, VUMeterConfig];
}

const emptyMeter: VUMeterConfig = { chip: "", channel: -1, mode: "scale_100", source: "cpu" };

export function VUSetting({ onEnabledChange }: { onEnabledChange: (enabled: boolean) => void }) {
  const { send, ready } = useJsonRpc();
  const [chips, setChips] = useState<PWMChip[]>([]);
  const [vuConfig, setVUConfig] = useState<VUConfig>({
    enabled: false,
    dj_mode: false,
    meters: [{ ...emptyMeter }, { ...emptyMeter, source: "ram" }],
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
      if (!Array.isArray(cfg.meters) || cfg.meters.length !== 2) return;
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
          disabled={!ready || !loaded || saving}
          onChange={e => saveConfig({ ...vuConfig, enabled: e.target.checked })}
        />
        <CheckboxWithLabel
          label={m.vu_dj_mode()}
          description={m.vu_dj_mode_description()}
          checked={vuConfig.dj_mode}
          disabled={!ready || !loaded || saving || !vuConfig.enabled}
          onChange={e => saveConfig({ ...vuConfig, dj_mode: e.target.checked })}
        />
      </div>
      {vuConfig.meters.map((meter, index) => {
        const chip = chips.find(c => c.path === meter.chip);
        const chipOptions = [
          { label: m.hardware_gpio_none(), value: "" },
          ...chips.map(c => ({ label: c.path, value: c.path })),
        ];
        // Keep a saved selection visible when its controller is unavailable.
        if (meter.chip && !chip) {
          chipOptions.push({ label: meter.chip, value: meter.chip });
        }
        const channelOptions = [
          { label: m.hardware_gpio_none(), value: "-1" },
          ...Array.from({ length: chip?.channels || 0 }, (_, i) => ({
            label: String(i),
            value: String(i),
          })),
        ];
        if (meter.channel >= 0 && !channelOptions.some(c => c.value === String(meter.channel))) {
          channelOptions.push({ label: String(meter.channel), value: String(meter.channel) });
        }
        const updateMeter = (updated: Partial<VUMeterConfig>) => {
          const meters: VUConfig["meters"] = [...vuConfig.meters];
          meters[index] = { ...meter, ...updated };
          saveConfig({ ...vuConfig, meters });
        };

        return (
          <div key={index} className="space-y-2">
            <h3 className="text-sm font-semibold">{m.vu_meter({ number: String(index + 1) })}</h3>
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
              <SelectMenuBasic
                label={m.vu_source()}
                options={sourceOptions}
                value={meter.source}
                disabled={!ready || !loaded || saving || vuConfig.dj_mode}
                onChange={e => updateMeter({ source: e.target.value as VUMeterConfig["source"] })}
              />
              <SelectMenuBasic
                label={m.vu_pwm_chip()}
                options={chipOptions}
                value={meter.chip}
                disabled={!ready || !loaded || saving}
                onChange={e => updateMeter({ chip: e.target.value, channel: -1 })}
              />
              <SelectMenuBasic
                label={m.vu_pwm_channel()}
                options={channelOptions}
                value={String(meter.channel)}
                disabled={!ready || !loaded || saving || !meter.chip}
                onChange={e => updateMeter({ channel: Number(e.target.value) })}
              />
              <SelectMenuBasic
                label={m.vu_mode()}
                options={modeOptions}
                value={meter.mode}
                disabled={!ready || !loaded || saving || vuConfig.dj_mode}
                onChange={e => updateMeter({ mode: e.target.value as VUMeterConfig["mode"] })}
              />
            </div>
          </div>
        );
      })}
      <p className="text-sm text-slate-700 dark:text-slate-300">{m.vu_mode_description()}</p>
    </div>
  );
}
