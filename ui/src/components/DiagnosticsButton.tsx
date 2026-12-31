import { useState } from "react";

import { Button } from "@components/Button";
import { useJsonRpc } from "@hooks/useJsonRpc";
import { m } from "@localizations/messages.js";
import notifications from "@/notifications";

export function DiagnosticsButton() {
  const [busy, setBusy] = useState(false);
  const { call } = useJsonRpc();
  async function download() {
    setBusy(true);
    try {
      const logs = await call<string>("getDiagnostics", {}, { timeoutMs: 30000 });
      const url = URL.createObjectURL(new Blob([logs], { type: "text/plain" }));
      const a = document.createElement("a");
      a.href = url;
      a.download = `xkvm-diagnostics-${new Date().toISOString().replace(/[:.]/g, "-")}.txt`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      notifications.success(m.advanced_success_download_diagnostics());
    } catch (err) {
      notifications.error(
        m.advanced_error_download_diagnostics({
          error: err instanceof Error ? err.message : String(err),
        }),
      );
    } finally {
      setBusy(false);
    }
  }
  return (
    <Button
      size="SM"
      theme="light"
      disabled={busy}
      loading={busy}
      text={m.advanced_download_diagnostics_button()}
      onClick={download}
    />
  );
}
