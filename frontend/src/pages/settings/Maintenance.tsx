// Settings › Server › Maintenance: the switch for the whole feature, and
// once it's on, the mechanic's provider. Off by default — until it's on,
// Maintenance has no sidebar entry and the Inbox offers no Investigate.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { put, type MaintenanceSettings } from "../../api";
import { LoadError, Loading, errorText } from "../../components/Async";
import { Section, StatusLine } from "../../components/Section";
import SettingRow, { SettingRows } from "../../components/SettingRow";
import Toggle from "../../components/Toggle";
import { maintenanceProviderQuery, maintenanceSettingsQuery } from "../../queries";
import { SettingsPage } from "./Frame";
import MechanicSection from "./MechanicSection";
import PatchSection from "./PatchSection";

export default function Maintenance() {
  const qc = useQueryClient();
  const q = useQuery(maintenanceSettingsQuery);
  const provider = useQuery({ ...maintenanceProviderQuery, enabled: !!q.data?.enabled });
  const save = useMutation({
    mutationFn: (s: Partial<MaintenanceSettings>) => put<MaintenanceSettings>("/api/maintenance/settings", s),
    onSuccess: (s) => qc.setQueryData(maintenanceSettingsQuery.queryKey, s),
  });
  const on = q.data?.enabled;

  return (
    <SettingsPage
      status={
        !q.data ? undefined : !on ? (
          <StatusLine>Off — Maintenance is hidden from the sidebar.</StatusLine>
        ) : provider.data && !provider.data.ready ? (
          <StatusLine tone="warn">On — connect think or add an API key below to start the mechanic.</StatusLine>
        ) : (
          <StatusLine tone="ok">On</StatusLine>
        )
      }
    >
      <Section id="enable" title="Maintenance">
        {!q.data && !q.isError && <Loading label="Loading…" />}
        {q.isError && <LoadError label="Couldn't load Maintenance's settings." error={q.error} onRetry={() => q.refetch()} />}
        {q.data && (
          <SettingRows>
            <SettingRow
              label="Turn on Maintenance"
              hint="Adds Maintenance to the sidebar — local patches, drift from upstream, and cases the mechanic works — and an Investigate button on Inbox errors and issues."
            >
              <Toggle checked={!!on} disabled={save.isPending} onChange={(v) => save.mutate({ enabled: v })} aria-label="Turn on Maintenance" />
            </SettingRow>
          </SettingRows>
        )}
        {save.isError && <p className="text-sm text-warn">{errorText(save.error, "Couldn't save")}</p>}
      </Section>

      {on && <MechanicSection />}
      {on && <PatchSection />}
    </SettingsPage>
  );
}
