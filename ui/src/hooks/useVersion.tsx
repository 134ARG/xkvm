import { useCallback } from "react";

import { useDeviceStore } from "@/hooks/stores";
import type { JsonRpcError } from "@/hooks/useJsonRpc";
import { getLocalVersion as getLocalVersionRpc } from "@/utils/jsonrpc";
import notifications from "@/notifications";
import { m } from "@localizations/messages.js";

export function useVersion() {
  const { appVersion, systemVersion, setAppVersion, setSystemVersion } = useDeviceStore();

  const getLocalVersion = useCallback(async () => {
    try {
      const result = await getLocalVersionRpc();
      setAppVersion(result.appVersion);
      setSystemVersion(result.systemVersion);
      return result;
    } catch (error: unknown) {
      const jsonRpcError = error as JsonRpcError;

      console.error("Failed to get device version", jsonRpcError);
      notifications.error(m.updates_failed_get_device_version({ error: jsonRpcError.message }));
      throw jsonRpcError;
    }
  }, [setAppVersion, setSystemVersion]);

  return {
    getLocalVersion,
    appVersion,
    systemVersion,
  };
}
