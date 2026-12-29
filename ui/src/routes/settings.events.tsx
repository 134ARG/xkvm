import { useEffect, useState } from "react";

import { Button } from "@components/Button";
import Checkbox from "@components/Checkbox";
import { InputFieldWithLabel } from "@components/InputField";
import { SettingsPageHeader } from "@components/SettingsPageheader";
import { SettingsItem } from "@components/SettingsItem";
import { useRTCStore } from "@hooks/stores";
import { eventRequest, saveEventConfig, type EventPage } from "@hooks/useHostEvents";
import { m } from "@localizations/messages.js";
import notifications from "@/notifications";
import { formatters } from "@/utils";

export default function HostEventSettings() {
  const channel = useRTCStore(s => s.rpcDataChannel);
  const [page, setPage] = useState<EventPage>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    if (channel?.readyState !== "open") return;
    let stopped = false;
    eventRequest({ statusOnly: true })
      .then(result => {
        if (!stopped) {
          setPage(result);
          setFailed(false);
        }
      })
      .catch(() => {
        if (!stopped) setFailed(true);
      });
    return () => {
      stopped = true;
    };
  }, [channel, retry]);
  return (
    <div className="space-y-5">
      <SettingsPageHeader
        title={m.host_events_title()}
        description={m.host_events_settings_description()}
      />
      {failed || channel?.readyState !== "open" ? (
        <div role="alert" className="space-y-2 text-sm">
          <p>{m.host_events_unavailable()}</p>
          <Button size="SM" theme="light" text={m.retry()} onClick={() => setRetry(v => v + 1)} />
        </div>
      ) : page ? (
        <RetentionForm key={JSON.stringify(page.config)} page={page} saved={setPage} />
      ) : (
        <p>{m.loading()}</p>
      )}
    </div>
  );
}

function RetentionForm({ page, saved }: { page: EventPage; saved: (page: EventPage) => void }) {
  const { config } = page;
  const [enabled, setEnabled] = useState(config.enabled);
  const [days, setDays] = useState(String(config.max_days));
  const [size, setSize] = useState(String(config.max_mib));
  const [saving, setSaving] = useState(false);
  const changed =
    enabled !== config.enabled ||
    Number(days) !== config.max_days ||
    Number(size) !== config.max_mib;
  const reduces =
    page.count > 0 && (Number(days) < config.max_days || Number(size) < config.max_mib);
  async function save() {
    if (!changed || saving) return;
    setSaving(true);
    try {
      const result = await saveEventConfig({
        enabled,
        max_days: Number(days),
        max_mib: Number(size),
      });
      saved(result);
      if (result.storageError) notifications.error(m.host_events_storage_error());
      else notifications.success(m.host_events_saved());
    } catch {
      notifications.error(m.host_events_save_error());
    } finally {
      setSaving(false);
    }
  }
  return (
    <form
      onSubmit={e => {
        e.preventDefault();
        void save();
      }}
    >
      <fieldset disabled={saving} className="space-y-5">
        <SettingsItem title={m.host_events_enabled()} description={m.host_events_enabled_hint()}>
          <Checkbox checked={enabled} onChange={e => setEnabled(e.target.checked)} />
        </SettingsItem>
        <div className="border-t border-slate-200 pt-4 dark:border-slate-700">
          <h3 className="text-base font-semibold">{m.host_events_retention()}</h3>
          <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">
            {m.host_events_retention_hint()}
          </p>
          <div className="mt-4 grid gap-4 xs:grid-cols-2">
            <InputFieldWithLabel
              label={m.host_events_days()}
              id="retention-days"
              type="number"
              required
              min={1}
              max={3650}
              step={1}
              value={days}
              onChange={e => setDays(e.target.value)}
            />
            <InputFieldWithLabel
              label={m.host_events_size()}
              id="retention-size"
              type="number"
              required
              min={1}
              max={256}
              step={1}
              value={size}
              onChange={e => setSize(e.target.value)}
            />
          </div>
        </div>
        {page.storageError && (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {m.host_events_storage_error()}
          </p>
        )}
        {reduces && (
          <p role="status" className="text-sm text-amber-700 dark:text-amber-300">
            {m.host_events_reduce()}
          </p>
        )}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <span className="text-xs text-slate-500 dark:text-slate-400">
            {m.host_events_usage({ count: page.count, size: formatters.bytes(page.bytes) })}
          </span>
          <Button
            type="submit"
            theme="primary"
            size="SM"
            loading={saving}
            disabled={!changed || saving}
            text={reduces ? m.host_events_save_cleanup() : m.host_events_save()}
          />
        </div>
      </fieldset>
    </form>
  );
}
