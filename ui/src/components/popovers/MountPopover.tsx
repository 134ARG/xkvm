import { useState } from "react";
import { LuHardDrive, LuPlus } from "react-icons/lu";
import { useClose } from "@headlessui/react";
import { useNavigate } from "react-router";
import { m } from "@localizations/messages.js";
import { Button } from "@components/Button";
import { GridCard } from "@components/Card";
import { formatters } from "@/utils";
import { refreshUSBStatus, useHidStore } from "@hooks/stores";
import { SettingsPageHeader } from "@components/SettingsPageheader";
import { useJsonRpc } from "@hooks/useJsonRpc";
import notifications from "@/notifications";

export default function MountPopover() {
  const { call } = useJsonRpc();
  const usb = useHidStore(s => s.usbStatus);
  const media = usb?.media;
  const [busy, setBusy] = useState(false);
  const close = useClose();
  const navigate = useNavigate();

  async function unmount() {
    setBusy(true);
    try {
      await call("unmountImage");
    } catch (error) {
      notifications.error(
        m.mount_unmount_error({ error: error instanceof Error ? error.message : String(error) }),
      );
    } finally {
      refreshUSBStatus();
      setBusy(false);
    }
  }

  return (
    <GridCard>
      <div className="space-y-4 p-4">
        <SettingsPageHeader
          title={m.mount_virtual_media()}
          description={m.mount_virtual_media_description()}
        />
        <div className="flex flex-col items-center gap-2 rounded-md bg-white px-3 py-6 text-sm dark:bg-slate-800">
          <LuHardDrive className="size-5" />
          {media ? (
            <>
              <strong className="max-w-full truncate" title={media.filename}>
                {media.filename}
              </strong>
              <span>
                {m.mount_mode_disk()} · {formatters.bytes(media.size)}
              </span>
            </>
          ) : (
            <span>
              {usb?.error ||
                (usb?.phase === "ready" && usb.massStorage
                  ? m.mount_no_mounted_media()
                  : m.usb_storage_unavailable())}
            </span>
          )}
        </div>
        <div className="flex justify-end gap-2">
          <Button size="SM" theme="blank" text={m.close()} onClick={() => close()} />
          {media ? (
            <Button
              size="SM"
              theme="light"
              loading={busy}
              disabled={busy}
              text={m.mount_unmount()}
              onClick={unmount}
            />
          ) : (
            <Button
              size="SM"
              theme="primary"
              text={m.mount_add_new_media()}
              LeadingIcon={LuPlus}
              onClick={() => {
                close();
                navigate("/mount");
              }}
            />
          )}
        </div>
      </div>
    </GridCard>
  );
}
