import { useState } from "react";

import { useHostDisplayConfig } from "@hooks/useHostDisplayConfig";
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
  const displaySettings = useHostDisplayConfig(vuEnabled);
  return (
    <div className="space-y-4">
      <SettingsPageHeader title={m.hardware_title()} description={m.hardware_page_description()} />

      <UsbDeviceSetting />

      <UsbInfoSetting />

      <GPIOSetting />

      <SensorSetting />

      <HostMetricsSetting settings={displaySettings} vuEnabled={vuEnabled} />

      <VFDSetting settings={displaySettings} />

      <VUSetting onEnabledChange={setVUEnabled} />
    </div>
  );
}
