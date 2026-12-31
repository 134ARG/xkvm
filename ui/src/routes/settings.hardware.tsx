import { useState } from "react";
import { useHidStore } from "@hooks/stores";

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
  const usb = useHidStore(s => s.usbStatus);
  return (
    <div className="space-y-4">
      <SettingsPageHeader title={m.hardware_title()} description={m.hardware_page_description()} />

      {usb?.media && (
        <p role="status" className="text-sm text-amber-700 dark:text-amber-300">
          {m.usb_unmount_first()}
        </p>
      )}
      {usb?.error && (
        <p role="alert" className="text-sm text-red-600 dark:text-red-400">
          {usb.error}
        </p>
      )}
      <fieldset
        disabled={!usb || !!usb.media || usb.phase === "reconfiguring"}
        className="space-y-4"
      >
        <UsbDeviceSetting />
        <UsbInfoSetting />
      </fieldset>

      <GPIOSetting />

      <SensorSetting />

      <HostMetricsSetting required={vfd.config.enabled || vuEnabled} />

      <VFDSetting settings={vfd} />

      <VUSetting onEnabledChange={setVUEnabled} />
    </div>
  );
}
