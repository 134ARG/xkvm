import { useState } from "react";

import { useVFDConfig } from "@hooks/useVFDConfig";
import { SettingsPageHeader } from "@components/SettingsPageheader";
import { UsbDeviceSetting } from "@components/UsbDeviceSetting";
import { UsbInfoSetting } from "@components/UsbInfoSetting";
import { GPIOSetting } from "@components/GPIOSetting";
import { SensorSetting } from "@components/SensorSetting";
import { HostMetricsSetting } from "@components/HostMetricsSetting";
import { VFDSetting } from "@components/VFDSetting";
import { VUSetting } from "@components/VUSetting";
import { m } from "@localizations/messages.js";

export default function SettingsHardwareRoute() {
  const [vuEnabled, setVUEnabled] = useState(false);
  const vfd = useVFDConfig();
  return (
    <div className="space-y-4">
      <SettingsPageHeader title={m.hardware_title()} description={m.hardware_page_description()} />

      <UsbDeviceSetting />

      <UsbInfoSetting />

      <GPIOSetting />

      <SensorSetting />

      <HostMetricsSetting required={vfd.config.enabled || vuEnabled} />

      <VFDSetting settings={vfd} />

      <VUSetting onEnabledChange={setVUEnabled} />
    </div>
  );
}
