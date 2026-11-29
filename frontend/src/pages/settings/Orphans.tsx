// Settings › Storage › Orphaned data: leftovers from deleted apps or
// edited specs.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, type Orphan } from "../../api";
import { ErrorLine, LoadError, Loading, phaseOf } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import { RowItem, RowList } from "../../components/SettingRow";
import { formatBytes, timeUntil } from "../../lib/format";
import { useErrorLine } from "../../lib/useErrorLine";
import { SettingsPage } from "./Frame";

const ORPHAN_LABELS: Record<string, string> = {
  data: "app data (app deleted)",
  volume: "volume removed from spec",
  backups: "backups (app deleted)",
  builds: "build checkout",
  postgres: "Postgres cluster set aside by an upgrade",
};

// When the janitor removes an orphan by itself, and on what condition: the
// server says when (removeAfter); what has to hold by then is the kind's.
function autoRemoval(o: Orphan): string {
  // A cluster set aside by an upgrade that never finished (or a rolled-back
  // attempt) may hold the only copy of the data, so it is never removed for you.
  if (o.kind === "postgres" && o.firstSeen && !o.removeAfter) {
    return "Left by an upgrade that didn't finish, so it may be the only copy of the data. Check it before you reclaim it.";
  }
  if (!o.removeAfter) return "";
  const due = new Date(o.removeAfter).getTime() <= Date.now();
  const when = due ? "at the next daily sweep" : timeUntil(o.removeAfter);
  switch (o.kind) {
    case "builds":
      return `Removed automatically ${when}.`;
    case "data":
      return `Removed automatically ${when} if a verified backup of ${o.app} is still kept.`;
    case "postgres":
      return `Removed automatically ${when}, or sooner once every app on Postgres has a verified backup taken since the upgrade.`;
  }
  return "";
}

// Leftovers from deleted apps or edited specs, surfaced here so they can be
// reclaimed instead of silently eating the disk. The janitor removes the
// few it can prove are safe to lose (a build checkout, a deleted app's data
// with a verified backup kept, an upgraded-away Postgres cluster) after a
// grace period; the rest stay until the operator decides.
export default function Orphans() {
  const [ask, dialog] = useConfirm();
  const qc = useQueryClient();
  const err = useErrorLine();
  const orphans = useQuery({
    queryKey: ["orphans"],
    queryFn: () => get<{ orphans: Orphan[] }>("/api/system/orphans"),
  });

  const reclaim = useMutation({
    mutationFn: (path: string) => post("/api/system/orphans/reclaim", { path }),
    onMutate: err.clear,
    onSuccess: () => {
      // Awaited: the row disappears as part of the action completing, not a
      // moment later, so nothing lingers that has already been deleted.
      return qc.invalidateQueries({ queryKey: ["orphans"] });
    },
    onError: err.fail("Reclaim failed"),
  });

  const list = orphans.data?.orphans ?? [];
  const phase = phaseOf(orphans, orphans.data?.orphans.length);
  return (
    <SettingsPage description="Data on disk that no installed app owns, listed here so it can be reclaimed instead of silently eating the disk. Build checkouts, a deleted app's data once a verified backup of it is kept, and an old Postgres cluster go by themselves after a grace period; everything else stays until you reclaim it.">
      {phase === "loading" ? (
        <Loading label="Scanning the data directory…" />
      ) : phase === "error" ? (
        // A failed scan is not a clean disk — never report it as one.
        <LoadError label="Couldn't scan for orphaned data." error={orphans.error} onRetry={() => orphans.refetch()} />
      ) : phase === "empty" ? (
        <p className="text-xs text-ink-muted">No orphaned data — everything on disk belongs to an installed app.</p>
      ) : (
        <RowList>
          {list.map((o) => (
            <RowItem
              key={o.path}
              title={<>{o.app} <span className="font-normal text-ink-muted">— {ORPHAN_LABELS[o.kind] ?? o.kind}</span></>}
              meta={
                <>
                  <span className="block truncate font-mono">{o.path}</span>
                  {autoRemoval(o) && <span className="block">{autoRemoval(o)}</span>}
                </>
              }
              actions={
                <>
                  <span className="text-xs tabular-nums text-ink-muted">{formatBytes(o.sizeBytes)}</span>
                  <Button
                    size="sm"
                    variant="danger"
                    disabled={reclaim.isPending}
                    onClick={async () => {
                      if (await ask({ title: `Delete ${o.path}?`, body: `${formatBytes(o.sizeBytes)} of ${o.app}'s leftovers. This cannot be undone.`, action: "Delete", danger: true })) {
                        reclaim.mutate(o.path);
                      }
                    }}
                  >
                    {reclaim.isPending && reclaim.variables === o.path ? "Deleting…" : "Reclaim"}
                  </Button>
                </>
              }
            />
          ))}
        </RowList>
      )}
      <ErrorLine error={err.error} />
      {dialog}
    </SettingsPage>
  );
}
