import React from "react";
import { isTauri } from "@tauri-apps/api/core";
import { openUrl } from "@tauri-apps/plugin-opener";

import { cx } from "@/cva.config";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

export default function ExtLink({
  className,
  href,
  id,
  target,
  children,
}: {
  className?: string;
  href: string;
  id?: string;
  target?: string;
  children: React.ReactNode;
}) {
  return (
    <a
      className={cx(className)}
      target={target ?? "_blank"}
      id={id}
      rel="noopener noreferrer"
      href={href}
      onClick={event => {
        if (!isTauri() || !/^https?:\/\//i.test(href)) return;
        event.preventDefault();
        void openUrl(href).catch(error => {
          notifications.error(m.external_link_open_error({ error: String(error) }));
        });
      }}
    >
      {children}
    </a>
  );
}
