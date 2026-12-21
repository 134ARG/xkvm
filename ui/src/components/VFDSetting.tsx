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

      <div className="grid grid-cols-1 items-start gap-4 xs:grid-cols-2">
        <div className="col-span-full flex flex-col items-start">
          <CheckboxWithLabel
            label={m.vfd_enabled()}
            description={m.vfd_enabled_description()}
            checked={config.enabled}
            disabled={!loaded || saving}
            onChange={e => saveConfig({ enabled: e.target.checked })}
          />
        </div>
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
            { label: m.vfd_theme_mika(), value: "mika" },
          ]}
          onChange={e => saveConfig({ theme: e.target.value as typeof config.theme })}
        />
        <InputFieldWithLabel
          key={config.devicePath}
          label={m.vfd_device_path()}
          placeholder={m.vfd_device_path_description()}
          title="/dev/hidrawN"
          className="min-w-0 placeholder:text-slate-500! dark:placeholder:text-slate-400!"
          defaultValue={config.devicePath}
          disabled={!loaded || saving || !config.enabled}
          onBlur={e => {
            if (e.target.value !== config.devicePath) {
              saveConfig({ devicePath: e.target.value });
            }
          }}
        />
      </div>
    </div>
  );
}
