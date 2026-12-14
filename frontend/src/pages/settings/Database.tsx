// Settings › Storage › Database. The shared Postgres cluster every
// database-backed app uses: its major, the live container, and the one
// button that moves it to the major this fog ships.

import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, type PostgresOutage, type PostgresStatus } from "../../api";
import { StatusLine } from "../../components/Section";
import { ErrorLine, Loading, Spinner } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import { formatBytes, formatDateTime } from "../../lib/format";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";
import ContainerFacts from "./ContainerFacts";
import { SettingsPage } from "./Frame";

// The shared Postgres cluster's major, and the one button that moves it to
// the major this fog ships. The data directory decides what runs, so a fog
// release never changes the cluster by itself — this is the only door.
// During the move the apps that use the cluster are stopped, every row is
// counted before and after, and any mismatch rolls back automatically; the
// old data directory is kept (Orphaned data, below) until reclaimed.
export default function Database() {
  const qc = useQueryClient();
  const err = useErrorLine();
  const [ask, dialog] = useConfirm();
  const status = useQuery({
    queryKey: ["postgres"],
    queryFn: () => get<PostgresStatus>("/api/system/postgres"),
    refetchInterval: (q) => (q.state.data?.upgrade.running ? 2000 : 30_000),
  });
  const st = status.data;
  const cluster = st?.cluster;
  const up = st?.upgrade;

  const upgrade = useMutation({
    mutationFn: () => post("/api/system/postgres/upgrade"),
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["postgres"] }),
    onError: err.fail("Upgrade failed to start"),
  });

  const cancel = useMutation({
    mutationFn: () => post("/api/system/postgres/upgrade/cancel"),
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["postgres"] }),
    onError: err.fail("Could not cancel the upgrade"),
  });

  async function stop() {
    const ok = await ask({
      title: "Cancel the Postgres upgrade?",
      body: (
        <p>
          Before the old cluster is set aside, the apps simply come back on it. After that, the step in progress is
          stopped and fog rolls back to the old cluster, exactly as it does on any failure.
        </p>
      ),
      action: "Cancel the upgrade",
    });
    if (ok) cancel.mutate();
  }

  async function start() {
    if (!cluster) return;
    const ok = await ask({
      title: `Upgrade the shared Postgres from ${cluster.major} to ${cluster.targetMajor}?`,
      body: (
        <>
          <p>Every app that uses it stops for the few minutes this takes.</p>
          <p>
            Fog dumps every database, starts a fresh cluster, restores, and checks every table's row count before the
            apps come back — any mismatch rolls back to Postgres {cluster.major} automatically. The old data directory
            is kept until a verified backup has the new cluster's data, or for two weeks.
          </p>
        </>
      ),
      action: `Upgrade to Postgres ${cluster.targetMajor}`,
    });
    if (ok) upgrade.mutate();
  }

  // No verdict about the cluster until the status has actually arrived.
  const summary = !st
    ? status.isError ? "status unavailable" : "checking…"
    : cluster?.error
      ? cluster.error
      : cluster?.fresh
        ? `no cluster yet — the first database-backed app starts Postgres ${cluster.targetMajor}`
        : `Postgres ${cluster?.major} · ${formatBytes(cluster?.dataBytes ?? 0)} of data`;

  return (
    <SettingsPage
      description={
        <>
          The shared cluster every database-backed app uses. Its major is decided by the data on disk;
          this fog ships Postgres {cluster?.targetMajor ?? "…"}.
        </>
      }
      status={
        !st && !status.isError ? (
          <Loading label="Checking the cluster…" />
        ) : (
          // No status is no verdict: "status unavailable" must not sit
          // behind a green dot claiming the cluster is fine.
          <StatusLine
            tone={!st ? "idle" : cluster?.error || cluster?.upgradeAvailable || up?.error ? "warn" : cluster?.fresh ? "idle" : "ok"}
          >
            {summary}
            {cluster?.upgradeAvailable && !up?.running && ` · Postgres ${cluster.targetMajor} available`}
          </StatusLine>
        )
      }
    >
      <div className="max-w-2xl space-y-4">
        <ContainerFacts which="postgres" absent="No cluster container yet — it starts with the first app that needs a database." />
        {cluster?.upgradeAvailable && !up?.running && (
          <Button variant="primary" onClick={start} disabled={upgrade.isPending}>
            {upgrade.isPending ? "Starting…" : `Upgrade to Postgres ${cluster.targetMajor}`}
          </Button>
        )}
        {cluster && !cluster.fresh && !cluster.upgradeAvailable && !cluster.error && !up?.running && (
          <p className="text-sm text-accent">✓ On the current major.</p>
        )}
        {up?.running && (
          <div className="flex items-center gap-2 text-sm text-ink">
            <Spinner tone="border-fog-500" />
            <span>{up.stage || "Starting…"}</span>
            <Button onClick={stop} disabled={cancel.isPending}>
              {cancel.isPending ? "Cancelling…" : "Cancel"}
            </Button>
          </div>
        )}
        {/* The stage log stays after the run — the last line is the verdict,
            and on a failure the lines above it are the diagnosis. */}
        {up && (up.running || up.done) && up.lines.length > 0 && (
          <pre className="max-h-48 overflow-y-auto rounded-md bg-fog-950 p-2 text-xs text-ink-muted">
            {up.lines.slice(-30).join("\n")}
          </pre>
        )}
        {up?.done && !up.error && (
          <p className="text-sm text-accent">✓ Upgraded to Postgres {up.to}. The apps are back.</p>
        )}
        {up?.error && (
          <p className={`text-sm ${up.rolledBack ? "text-warn" : "text-warn"}`}>{up.error}</p>
        )}
        {cluster && cluster.retired.length > 0 && (
          <p className="text-xs text-ink-muted">
            Kept from earlier upgrades: {cluster.retired.map((r) => `${r.path.split("/").pop()} (${formatBytes(r.sizeBytes)})`).join(", ")}.
            Reclaim under <Link to={paths.settings("storage/orphans")} className="underline">Orphaned data</Link> once you are satisfied with the migrated data.
          </p>
        )}
        {st && <Outages outages={st.outages} />}
        <ErrorLine error={err.error} />
        {dialog}
      </div>
    </SettingsPage>
  );
}

// The times the cluster couldn't be reached. While it is gone every app
// that uses it reports the lost connection; those errors are counted here,
// against the outage, instead of each opening a group on the Errors tab.
// The ones fog caused itself — a new setting, an upgrade — are marked so.
function Outages({ outages }: { outages: PostgresOutage[] }) {
  if (outages.length === 0) {
    return <p className="text-hint text-ink-muted">No outages on record.</p>;
  }
  return (
    <div className="space-y-1">
      <h3 className="text-sm font-medium text-ink">Outages</h3>
      <p className="text-hint text-ink-muted">
        The apps' lost-connection errors during an outage are counted here rather than on the Errors tab.
      </p>
      <ul className="divide-y divide-divider text-sm">
        {outages.map((o) => {
          const total = Object.values(o.errors).reduce((a, b) => a + b, 0);
          const byApp = Object.entries(o.errors)
            .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
            .map(([app, n]) => `${app} ${n}`)
            .join(", ");
          return (
            <li key={o.id} className="py-1.5">
              <span className="text-ink">{formatDateTime(o.startedAt)}</span>
              <span className="mx-1.5 text-ink-faint">·</span>
              {o.endedAt ? (
                <span className="text-ink-muted">{outageLength(o.startedAt, o.endedAt)}</span>
              ) : (
                <span className="text-warn">still unreachable</span>
              )}
              <span className="mx-1.5 text-ink-faint">·</span>
              <span className={o.planned ? "text-ink-muted" : "text-warn"}>
                {o.planned ? `fog's doing${o.reason ? ` (${o.reason})` : ""}` : "not fog's doing"}
              </span>
              {total > 0 && (
                <span className="block text-xs text-ink-muted">
                  {total} {total === 1 ? "error" : "errors"} counted: {byApp}
                </span>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

// "40s", "2m 10s", "1h 5m" — the length pgwatch.Duration gives the notice.
function outageLength(from: string, to: string): string {
  const s = Math.max(0, Math.round((new Date(to).getTime() - new Date(from).getTime()) / 1000));
  if (Number.isNaN(s)) return "";
  if (s < 60) return `${s}s`;
  if (s < 3600) return s % 60 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${s / 60}m`;
  const m = Math.floor(s / 60) % 60;
  return m ? `${Math.floor(s / 3600)}h ${m}m` : `${Math.floor(s / 3600)}h`;
}

