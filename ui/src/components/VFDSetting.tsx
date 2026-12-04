import type { HostDisplaySettings } from "@hooks/useHostDisplayConfig";
import { CheckboxWithLabel } from "@components/Checkbox";
import { InputFieldWithLabel } from "@components/InputField";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { m } from "@localizations/messages.js";

export function VFDSetting({ settings }: { settings: HostDisplaySettings }) {
  const { config, loaded, saving, saveConfig } = settings;

  return (
    <div className="space-y-4">
      <div className="h-px w-full bg-slate-800/10 dark:bg-slate-300/20" />

      <SettingsSectionHeader title={m.vfd_display_title()} description={m.vfd_description()} />

      <div className="flex flex-col items-start">
        <CheckboxWithLabel
          label={m.vfd_enabled()}
          description={m.vfd_enabled_description()}
          checked={config.enabled}
          disabled={!loaded || saving}
          onChange={e => saveConfig({ enabled: e.target.checked })}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 md:items-start">
        <SelectMenuBasic
          label={m.vfd_theme()}
          value={config.theme}
          disabled={!loaded || saving}
          options={[
            { label: m.vfd_theme_numeric(), value: "numeric" },
            { label: m.vfd_theme_smart_trends(), value: "smart_trends" },
            { label: m.vfd_theme_smart_numeric(), value: "smart_numeric" },
            { label: m.vfd_theme_dense(), value: "dense" },
            { label: m.vfd_theme_triple_bar(), value: "triple_bar" },
            { label: m.vfd_theme_cpu(), value: "cpu" },
          ]}
          onChange={e => saveConfig({ theme: e.target.value as typeof config.theme })}
        />
        <div className="space-y-2">
          <InputFieldWithLabel
            key={config.devicePath}
            label={m.vfd_device_path()}
            placeholder="/dev/hidrawN"
            defaultValue={config.devicePath}
            disabled={!loaded || saving || !config.enabled}
            onBlur={e => {
              if (e.target.value !== config.devicePath) {
                saveConfig({ devicePath: e.target.value });
              }
            }}
          />
          <p className="text-sm text-slate-700 dark:text-slate-300">
            {m.vfd_device_path_description()}
          </p>
        </div>
      </div>
    </div>
  );
}
