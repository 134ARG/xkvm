import { Fragment, useEffect, useState } from "react";

import { useJsonRpc } from "@hooks/useJsonRpc";
import { m } from "@localizations/messages.js";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import notifications from "@/notifications";

interface HardwarePort {
  path: string;
  info: string;
}

interface GPIOLine {
  chip: string;
  line: number;
  active_high: boolean;
}

type GPIOConfig = Record<"power" | "reset" | "power_led" | "hdd_led", GPIOLine>;

export function GPIOSetting() {
  const { call, ready } = useJsonRpc();
  const [chips, setChips] = useState<HardwarePort[]>([]);
  const [config, setConfig] = useState<GPIOConfig>();
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    const options = { signal: controller.signal };
    call<GPIOConfig>("getGPIOConfig", {}, options)
      .then(settings => {
        if (!settings.power || !settings.reset || !settings.power_led || !settings.hdd_led)
          throw new Error("Unexpected GPIO configuration");
        setConfig(settings);
      })
      .catch(error => {
        if (!controller.signal.aborted)
          notifications.error(m.hardware_gpio_load_error({ error: error.message }));
      });
    call<HardwarePort[]>("getGPIOChips", {}, options)
      .then(ports => setChips(ports ?? []))
      .catch(error => {
        if (!controller.signal.aborted) console.error("Failed to list GPIO chips", error);
      });
    return () => controller.abort();
  }, [ready, call]);

  // Several signals often share the same controller.
  useEffect(() => {
    if (!ready || !config) return;
    const controller = new AbortController();
    const names = new Set(
      Object.values(config)
        .map(pin => pin.chip)
        .filter(Boolean),
    );
    for (const chip of names) {
      call<number>("getGPIOChipLines", { chip }, { signal: controller.signal })
        .then(count => setCounts(previous => ({ ...previous, [chip]: count })))
        .catch(error => {
          if (!controller.signal.aborted) console.error("Failed to read GPIO line count", error);
        });
    }
    return () => controller.abort();
  }, [config, ready, call]);

  if (!config) return null;
  const saveLine = async (key: keyof GPIOConfig, patch: Partial<GPIOLine>) => {
    const updated = { ...config, [key]: { ...config[key], ...patch } };
    setSaving(true);
    try {
      await call<void>("setGPIOConfig", { gpioConfig: updated });
      setConfig(updated);
    } catch (error) {
      notifications.error(
        m.hardware_gpio_save_error({
          error: error instanceof Error ? error.message : String(error),
        }),
      );
    } finally {
      setSaving(false);
    }
  };

  const signals = [
    [
      "power",
      m.hardware_gpio_pwr_chip(),
      m.hardware_gpio_pwr_line(),
      m.hardware_gpio_pwr_active_level(),
    ],
    [
      "reset",
      m.hardware_gpio_rst_chip(),
      m.hardware_gpio_rst_line(),
      m.hardware_gpio_rst_active_level(),
    ],
    [
      "power_led",
      m.hardware_gpio_pwr_led_chip(),
      m.hardware_gpio_pwr_led_line(),
      m.hardware_gpio_pwr_led_active_level(),
    ],
    [
      "hdd_led",
      m.hardware_gpio_hdd_led_chip(),
      m.hardware_gpio_hdd_led_line(),
      m.hardware_gpio_hdd_led_active_level(),
    ],
  ] as const;
  const chipOptions = [
    { label: m.hardware_gpio_none(), value: "" },
    ...chips.map(c => ({ label: `${c.path} — ${c.info}`, value: c.path })),
  ];
  const activeLevelOptions = [
    { label: m.hardware_gpio_active_high(), value: "true" },
    { label: m.hardware_gpio_active_low(), value: "false" },
  ];

  return (
    <div className="space-y-4">
      <div className="h-px w-full bg-slate-800/10 dark:bg-slate-300/20" />
      <SettingsSectionHeader
        title={m.hardware_gpio_title()}
        description={m.hardware_gpio_description()}
      />
      <div className="grid grid-cols-3 gap-4">
        {signals.map(([key, chipLabel, lineLabel, activeLabel]) => {
          const pin = config[key];
          const lineOptions = [
            { label: m.hardware_gpio_none(), value: "-1" },
            ...Array.from({ length: counts[pin.chip] ?? 0 }, (_, i) => ({
              label: String(i),
              value: String(i),
            })),
          ];
          return (
            <Fragment key={key}>
              <SelectMenuBasic
                label={chipLabel}
                options={chipOptions}
                value={pin.chip}
                disabled={!ready || saving}
                onChange={e => saveLine(key, { chip: e.target.value, line: -1 })}
              />
              <SelectMenuBasic
                label={lineLabel}
                options={lineOptions}
                value={String(pin.line)}
                disabled={!ready || saving || !pin.chip}
                onChange={e => saveLine(key, { line: Number(e.target.value) })}
              />
              <SelectMenuBasic
                label={activeLabel}
                options={activeLevelOptions}
                value={String(pin.active_high)}
                disabled={!ready || saving || !pin.chip}
                onChange={e => saveLine(key, { active_high: e.target.value === "true" })}
              />
            </Fragment>
          );
        })}
      </div>
    </div>
  );
}
