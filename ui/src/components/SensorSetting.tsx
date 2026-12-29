import { ChangeEvent, useCallback, useEffect, useMemo, useState } from "react";

import { JsonRpcResponse, useJsonRpc } from "@hooks/useJsonRpc";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

interface SensorFeature {
  path: string;
  label: string;
  value: number;
}

interface SensorChip {
  chip: string;
  adapter: string;
  features: SensorFeature[];
}

interface SensorConfig {
  env_chip: string;
  temp_feature: string;
  hum_feature: string;
  soc_chip: string;
  soc_feature: string;
}

const emptyConfig: SensorConfig = {
  env_chip: "",
  temp_feature: "",
  hum_feature: "",
  soc_chip: "",
  soc_feature: "",
};

export function SensorSetting() {
  const { send } = useJsonRpc();
  const [chips, setChips] = useState<SensorChip[]>([]);
  const [sensorConfig, setSensorConfig] = useState<SensorConfig>(emptyConfig);

  useEffect(() => {
    send("getSensorChips", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) return;
      setChips((resp.result as SensorChip[]) || []);
    });
    send("getSensorConfig", {}, (resp: JsonRpcResponse) => {
      if ("error" in resp) return;
      setSensorConfig((resp.result as SensorConfig) || emptyConfig);
    });
  }, [send]);

  const saveSensorConfig = useCallback(
    (updated: SensorConfig) => {
      send("setSensorConfig", { sensorConfig: updated }, (resp: JsonRpcResponse) => {
        if ("error" in resp) {
          notifications.error(
            m.sensor_save_error({ error: String(resp.error.data || m.unknown_error()) }),
          );
          return;
        }
        setSensorConfig(updated);
      });
    },
    [send],
  );

  const chipOptions = useMemo(
    () => [
      { label: m.sensor_none(), value: "" },
      ...chips.map(c => ({ label: `${c.chip} - ${c.adapter}`, value: c.chip })),
    ],
    [chips],
  );

  const featureOptions = useCallback(
    (chipName: string) => {
      const chip = chips.find(c => c.chip === chipName);
      return [
        { label: m.sensor_none(), value: "" },
        ...(chip?.features.map(f => ({
          label: `${f.label} (${f.value.toFixed(1)})`,
          value: f.path,
        })) || []),
      ];
    },
    [chips],
  );

  return (
    <div className="space-y-4">
      <div className="h-px w-full bg-slate-800/10 dark:bg-slate-300/20" />

      <SettingsSectionHeader
        title={m.sensor_case_sensors_title()}
        description={m.sensor_case_sensors_description()}
      />

      <div className="grid grid-cols-3 gap-4">
        <SelectMenuBasic
          label={m.sensor_environment_chip()}
          options={chipOptions}
          value={sensorConfig.env_chip}
          onChange={(e: ChangeEvent<HTMLSelectElement>) => {
            const updated = {
              ...sensorConfig,
              env_chip: e.target.value,
              temp_feature: "",
              hum_feature: "",
            };
            saveSensorConfig(updated);
          }}
        />
        <SelectMenuBasic
          label={m.sensor_temperature()}
          options={featureOptions(sensorConfig.env_chip)}
          value={sensorConfig.temp_feature}
          disabled={!sensorConfig.env_chip}
          onChange={(e: ChangeEvent<HTMLSelectElement>) => {
            saveSensorConfig({ ...sensorConfig, temp_feature: e.target.value });
          }}
        />
        <SelectMenuBasic
          label={m.sensor_humidity()}
          options={featureOptions(sensorConfig.env_chip)}
          value={sensorConfig.hum_feature}
          disabled={!sensorConfig.env_chip}
          onChange={(e: ChangeEvent<HTMLSelectElement>) => {
            saveSensorConfig({ ...sensorConfig, hum_feature: e.target.value });
          }}
        />
        <SelectMenuBasic
          label={m.sensor_soc_chip()}
          options={chipOptions}
          value={sensorConfig.soc_chip}
          onChange={(e: ChangeEvent<HTMLSelectElement>) => {
            const updated = { ...sensorConfig, soc_chip: e.target.value, soc_feature: "" };
            saveSensorConfig(updated);
          }}
        />
        <SelectMenuBasic
          label={m.sensor_soc_temperature()}
          options={featureOptions(sensorConfig.soc_chip)}
          value={sensorConfig.soc_feature}
          disabled={!sensorConfig.soc_chip}
          onChange={(e: ChangeEvent<HTMLSelectElement>) => {
            saveSensorConfig({ ...sensorConfig, soc_feature: e.target.value });
          }}
        />
      </div>
    </div>
  );
}
