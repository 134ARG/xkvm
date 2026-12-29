import { useState, useMemo, useEffect, useCallback, useRef, type ReactNode } from "react";

import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsItem } from "@components/SettingsItem";
import { SettingsPageHeader } from "@components/SettingsPageheader";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import { Button, LinkButton } from "@components/Button";
import Pill, { PillTheme } from "@components/Pill";
import LoadingSpinner from "@components/LoadingSpinner";
import { useRTCStore } from "@/hooks/stores";
import { useJsonRpc, type JsonRpcRequest } from "@/hooks/useJsonRpc";
import { isNative } from "@/api";
import {
  BackendUpdateInfo,
  BackendUpdateStatus,
  getBackendUpdateStatus,
  cancelBackendUpdate,
  checkBackendUpdate,
  tryUpdateBackend,
} from "@/utils/backendUpdate";
import notifications from "@/notifications";
import {
  getLocale,
  setLocale,
  locales,
  baseLocale,
  cookieName,
  localStorageKey,
} from "@localizations/runtime.js";
import { m } from "@localizations/messages.js";
import { deleteCookie, formatters, map_locale_code_to_name } from "@/utils";

// JSON-RPC internal errors put the useful text in `data`; `message` is a
// generic "Internal error".
function rpcErrorMessage(error: unknown): string {
  const e = error as { data?: unknown; message?: string };
  if (typeof e?.data === "string" && e.data) return e.data;
  return e?.message || m.unknown_error();
}

function updateMessage(status: BackendUpdateStatus) {
  switch (status.phase) {
    case "checking":
      return m.general_update_checking_title();
    case "verifying":
      return m.general_backend_verifying();
    case "installing":
      return m.general_backend_updating();
    default:
      return status.attempt > 1
        ? m.general_backend_retry({ attempt: status.attempt })
        : m.general_update_status_downloading({ update_type: m.general_backend_name() });
  }
}

function updateFailure(phase: BackendUpdateStatus["phase"], error: string) {
  switch (phase) {
    case "checking":
      return m.updates_failed_check({ error });
    case "verifying":
      return m.general_backend_verify_failed({ error });
    case "installing":
      return m.general_backend_install_failed({ error });
    default:
      return m.general_backend_download_failed({ error });
  }
}

export default function SettingsGeneralRoute() {
  const [currentLocale, setCurrentLocale] = useState(getLocale());

  const localeOptions = useMemo(() => {
    return ["", ...locales].map(code => {
      const [localizedName, nativeName] = map_locale_code_to_name(currentLocale, code);
      // don't repeat the name if it's the same in both locales (or blank)
      const label =
        nativeName && nativeName !== localizedName
          ? `${localizedName} - ${nativeName}`
          : localizedName;
      return { value: code, label: label };
    });
  }, [currentLocale]);

  const handleLocaleChange = (newLocale: string) => {
    if (newLocale === currentLocale) return;

    let validLocale = newLocale as (typeof locales)[number];

    if (newLocale !== "") {
      if (!locales.includes(validLocale)) {
        validLocale = baseLocale;
      }

      setLocale(validLocale); // tell the i18n system to change locale
    } else {
      localStorage.removeItem(localStorageKey);
      deleteCookie(cookieName, "", "/");
      window.location.reload();
    }

    setCurrentLocale(validLocale);
    notifications.success(m.locale_change_success({ locale: validLocale || m.locale_auto() }));
  };

  return (
    <div className="space-y-4">
      <SettingsPageHeader title={m.general_title()} description={m.general_page_description()} />

      <div className="space-y-4">
        <div className="space-y-4 pb-2">
          <div className="space-y-4">
            <SettingsItem
              badge={m.beta()}
              badgeTheme="info"
              title={m.user_interface_language_title()}
              description={m.user_interface_language_description()}
            >
              <SelectMenuBasic
                size="SM"
                label=""
                value={currentLocale}
                options={localeOptions}
                onChange={e => {
                  handleLocaleChange(e.target.value);
                }}
              />
            </SettingsItem>
          </div>

          <UpdateSection />
        </div>
      </div>
    </div>
  );
}

function UpdateSection() {
  const [info, setInfo] = useState<BackendUpdateInfo | null>(null);
  const [checking, setChecking] = useState(true);
  const [update, setUpdate] = useState<BackendUpdateStatus | null>(null);
  const [connectorVersion, setConnectorVersion] = useState<string | null>(null);
  const updating = !!update;
  const installing = update?.phase === "installing";
  const peerConnectionState = useRTCStore(s => s.peerConnectionState);
  const channel = useRTCStore(s => s.rpcDataChannel);
  const sawDisconnectRef = useRef(false);

  // A progress event can arrive while a snapshot is in flight. Never replace
  // a newer event with an older snapshot from the device or previous channel.
  const revision = useRef(0);
  const applyUpdate = useCallback((next: BackendUpdateStatus | null) => {
    revision.current++;
    if (next?.phase !== "installing") sawDisconnectRef.current = false;
    setUpdate(next);
  }, []);

  useJsonRpc(
    useCallback(
      (payload: JsonRpcRequest) => {
        const status = payload.params as BackendUpdateStatus & { error?: string };
        switch (payload.method) {
          case "backendUpdateProgress":
            applyUpdate({ ...status, phase: status.phase || "downloading" });
            break;
          case "backendUpdateInstalling":
            applyUpdate({ phase: "installing", downloaded: 0, total: 0, attempt: 0 });
            break;
          case "backendUpdateFailed":
            notifications.error(updateFailure(status.phase, status.error || m.unknown_error()));
            applyUpdate(null);
            break;
          case "backendUpdateCanceled":
            applyUpdate(null);
            break;
        }
      },
      [applyUpdate],
    ),
  );

  useEffect(() => {
    if (channel?.readyState !== "open") return;
    const before = revision.current;
    let disposed = false;
    getBackendUpdateStatus()
      .then(status => {
        if (!disposed && revision.current === before) applyUpdate(status.phase ? status : null);
      })
      .catch(() => {
        // The progress stream remains usable if the status request fails.
      });
    return () => {
      disposed = true;
    };
  }, [channel, applyUpdate]);

  useEffect(() => {
    if (!update) return;
    const before = revision.current;
    const timeout = setTimeout(
      async () => {
        if (revision.current !== before) return;
        const status =
          channel?.readyState === "open" ? await getBackendUpdateStatus().catch(() => null) : null;
        if (revision.current !== before) return;
        if (!status?.phase || installing) {
          notifications.error(
            installing ? m.general_backend_update_timeout() : m.general_backend_no_progress(),
          );
        }
        // A missing event isn't permission to start a second install.
        applyUpdate(status?.phase ? status : null);
      },
      installing ? 180000 : 90000,
    );
    return () => clearTimeout(timeout);
  }, [update, installing, channel, applyUpdate]);

  const check = useCallback(async () => {
    if (channel?.readyState !== "open") return;
    setChecking(true);
    try {
      const result = await checkBackendUpdate();
      if (channel === useRTCStore.getState().rpcDataChannel) setInfo(result);
    } catch (error) {
      if (channel !== useRTCStore.getState().rpcDataChannel || channel.readyState !== "open")
        return;
      notifications.error(m.updates_failed_check({ error: rpcErrorMessage(error) }));
    } finally {
      if (channel === useRTCStore.getState().rpcDataChannel) setChecking(false);
    }
  }, [channel]);

  useEffect(() => {
    // A reconnected device may already be running the version we just installed.
    setInfo(null);
    void check();
  }, [check]);

  // Read the Tauri Connector version when running as the native app.
  useEffect(() => {
    if (!isNative) return;
    import("@tauri-apps/api/app")
      .then(({ getVersion }) => getVersion())
      .then(setConnectorVersion)
      .catch(() => setConnectorVersion(null));
  }, []);

  // Only once the install starts does the service restart and the connection
  // drop; reload after it cycles. Gating on `installing` (not `updating`) avoids
  // a transient WebRTC blip during the download triggering a premature reload.
  useEffect(() => {
    if (!installing) return;
    if (peerConnectionState && peerConnectionState !== "connected") {
      sawDisconnectRef.current = true;
    } else if (sawDisconnectRef.current && peerConnectionState === "connected") {
      window.location.reload();
    }
  }, [installing, peerConnectionState]);

  const onUpdateNow = useCallback(async () => {
    applyUpdate({ phase: "checking", downloaded: 0, total: 0, attempt: 0 });
    const before = revision.current;
    try {
      await tryUpdateBackend();
    } catch (error) {
      if (revision.current !== before) return;
      notifications.error(m.general_backend_start_failed({ error: rpcErrorMessage(error) }));
      applyUpdate(null);
    }
  }, [applyUpdate]);

  const onCancel = useCallback(async () => {
    try {
      await cancelBackendUpdate();
      // Wait for backendUpdateCanceled: installation may already have begun.
    } catch (error) {
      notifications.error(m.general_backend_cancel_failed({ error: rpcErrorMessage(error) }));
    }
  }, []);

  const connectorUpdateAvailable =
    isNative &&
    !!connectorVersion &&
    !!info?.latestVersion &&
    connectorVersion !== info.latestVersion;

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-x-8">
        <SettingsSectionHeader
          title={m.general_versions_title()}
          description={m.general_versions_description()}
        />
        <Button
          size="SM"
          theme="light"
          text={m.general_check_for_updates()}
          onClick={check}
          loading={checking}
          disabled={checking || updating}
        />
      </div>

      <VersionRow
        name={m.general_backend_name()}
        version={info?.currentVersion}
        status={
          updating
            ? { theme: "info", label: m.general_status_updating() }
            : info?.updateAvailable
              ? { theme: "info", label: m.general_status_update_available() }
              : info
                ? { theme: "success", label: m.general_status_up_to_date() }
                : undefined
        }
        description={update ? updateMessage(update) : undefined}
        loading={updating}
      >
        {updating ? (
          // During the download the update button doubles as cancel; once
          // installing there's no going back, so no button.
          !installing ? (
            <Button size="SM" theme="light" text={m.cancel()} onClick={onCancel} />
          ) : null
        ) : info?.updateAvailable ? (
          info.canAutoUpdate ? (
            <Button size="SM" theme="primary" text={m.general_update_now()} onClick={onUpdateNow} />
          ) : (
            <LinkButton
              to={info.releaseUrl}
              size="SM"
              theme="light"
              text={m.general_download_update()}
            />
          )
        ) : null}
      </VersionRow>

      {update?.phase === "downloading" && <DownloadProgress progress={update} />}

      {isNative && (
        <VersionRow
          name={m.general_connector_name()}
          version={connectorVersion ?? undefined}
          status={
            connectorUpdateAvailable
              ? { theme: "info", label: m.general_status_update_available() }
              : connectorVersion
                ? { theme: "success", label: m.general_status_up_to_date() }
                : undefined
          }
        >
          {connectorUpdateAvailable && info ? (
            <LinkButton
              to={info.releaseUrl}
              size="SM"
              theme="light"
              text={m.general_download_update()}
            />
          ) : null}
        </VersionRow>
      )}
    </div>
  );
}

function VersionRow({
  name,
  version,
  status,
  description,
  loading,
  children,
}: {
  name: string;
  version?: string;
  status?: { theme: PillTheme; label: string };
  description?: string;
  loading?: boolean;
  children?: ReactNode;
}) {
  return (
    <div className="flex items-center justify-between gap-x-8">
      <div className="space-y-1">
        <div className="flex items-center gap-x-2">
          <span className="text-base font-semibold text-black dark:text-white">{name}</span>
          {version && <Pill theme="neutral">v{version}</Pill>}
          {status && <Pill theme={status.theme}>{status.label}</Pill>}
          {loading && <LoadingSpinner className="h-4 w-4 text-blue-500" />}
        </div>
        {description && (
          <div className="text-sm text-slate-700 dark:text-slate-300">{description}</div>
        )}
      </div>
      {children ? <div>{children}</div> : null}
    </div>
  );
}

function DownloadProgress({
  progress,
}: {
  progress: { downloaded: number; total: number } | null;
}) {
  const hasTotal = !!progress && progress.total > 0;
  const percent = hasTotal ? Math.min((progress.downloaded / progress.total) * 100, 100) : 0;

  return (
    <div className="space-y-1">
      <div className="h-2 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-700">
        <div
          className={
            hasTotal
              ? "h-2 bg-blue-700 transition-all duration-300 ease-out"
              : "h-2 w-full animate-pulse bg-blue-700"
          }
          style={hasTotal ? { width: `${percent}%` } : undefined}
        />
      </div>
      <div className="text-xs text-slate-600 dark:text-slate-300">
        {progress
          ? hasTotal
            ? `${formatters.bytes(progress.downloaded)} / ${formatters.bytes(progress.total)} (${Math.round(percent)}%)`
            : formatters.bytes(progress.downloaded)
          : m.general_status_updating()}
      </div>
    </div>
  );
}
