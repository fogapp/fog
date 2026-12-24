// The deploy tray: a bottom-left panel, on every page, while any app is
// deploying, updating, or rolling back — one row per app with its stage and
// how far along it is. Fog doesn't know a deploy's percentage; it knows how
// long this app's last few deploys took, so the bar is that clock, held
// short of the end until the deploy really finishes. An app with no history
// (or an update still snapshotting, before its deploy starts) gets a
// sweeping bar and its stage alone. Apps whose build is waiting its turn
// have nothing to measure yet: they get no rows, only a line under the
// title saying how many are in the queue. A finished row says how it ended;
// successes clear themselves, failures wait to be dismissed — or for the
// app's next deploy to end, even one too quick (or run while the tab was
// hidden) for the live list to catch.
//
// The tray floats over the page's bottom-left corner, which on some pages is
// where the work is (a reply box, a save bar), so it can always be closed.
// Closing hides the deploys running at that moment and nothing else: the
// next deploy to start brings the tray back, and so does one of the hidden
// ones failing. Meanwhile the sidebar says they are still running, and a
// click there reopens the tray (lib/deployTray).

import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, type DeployStatusResponse } from "../api";
import { Spinner } from "./Async";
import { appsKey } from "../lib/useApps";
import { deployStatusKey } from "../lib/useAppData";
import { closedDeploys, liveDeploysQuery, setClosedDeploys, useClosedDeploys } from "../lib/deployTray";
import { Hint } from "@/fog-ui/fog/hint";
import { useSidebar } from "@/fog-ui/ui/sidebar";

// How long a finished success stays on screen before it clears itself.
const successLinger = 8_000;

// finishedAt is the deploy the row reports on, so a later one can replace it.
type Ended = { app: string; status: "succeeded" | "failed" | "cancelled" | "unknown"; at: number; finishedAt?: string };

export default function DeployTray() {
  const qc = useQueryClient();
  const { data, dataUpdatedAt } = useQuery(liveDeploysQuery);
  const live = data?.deploys ?? [];
  const [ended, setEnded] = useState<Ended[]>([]);
  const [open, setOpen] = useState(true);
  // The apps whose running deploy the tray was closed on.
  const closed = useClosedDeploys();
  const shown = live.filter((d) => !closed.has(d.app));
  const queued = shown.filter((d) => d.queued);
  const running = shown.filter((d) => !d.queued);
  const now = useNow(running.length > 0);
  const { state: sidebar, isMobile } = useSidebar();

  // An app that leaves the list has finished: ask how it went, and refresh
  // what the rest of the UI shows about it.
  const seen = useRef<Set<string>>(new Set());
  useEffect(() => {
    if (!data) return;
    const names = new Set(data.deploys.map((d) => d.app));
    const gone = [...seen.current].filter((n) => !names.has(n));
    seen.current = names;
    // An app deploying again drops the row saying how its last one ended.
    setEnded((prev) => (prev.some((e) => names.has(e.app)) ? prev.filter((e) => !names.has(e.app)) : prev));
    if (gone.length === 0) return;
    // A deploy the tray was closed on stays out of sight if it went well;
    // any other ending is news, and gets its row. Either way the app's next
    // deploy is a new one, and shows.
    const hidden = new Set(gone.filter((n) => closedDeploys().has(n)));
    if (hidden.size > 0) setClosedDeploys(new Set([...closedDeploys()].filter((n) => !hidden.has(n))));
    qc.invalidateQueries({ queryKey: appsKey });
    for (const app of gone) {
      qc.invalidateQueries({ queryKey: deployStatusKey(app) });
      get<DeployStatusResponse>(`/api/apps/${app}/deploy-status`)
        .then((s) => ({ status: statusOf(s), finishedAt: s.last?.finishedAt }))
        .catch(() => ({ status: "unknown" as const, finishedAt: undefined }))
        .then((r) => {
          if (hidden.has(app) && r.status === "succeeded") return;
          setEnded((prev) => [...prev.filter((e) => e.app !== app), { app, ...r, at: Date.now() }]);
        });
    }
  }, [data, qc]);

  // A row still standing (failed, cancelled, unknown) keeps asking how the
  // app's latest deploy went: the live list only sees deploys that outlast
  // a poll, and polls pause in a hidden tab, so an automated redeploy can
  // come and go unseen. A newer finished deploy replaces the row.
  const held = ended.filter((e) => e.status !== "succeeded" && !live.some((d) => d.app === e.app));
  const latest = useQueries({
    queries: held.map((e) => ({
      queryKey: deployStatusKey(e.app),
      queryFn: () => get<DeployStatusResponse>(`/api/apps/${e.app}/deploy-status`),
      refetchInterval: 5000,
    })),
  });
  const latestKey = latest.map((q) => `${q.dataUpdatedAt}:${q.data?.last?.finishedAt}:${q.data?.last?.status}`).join("|");
  useEffect(() => {
    const newer = new Map<string, Ended>();
    held.forEach((e, i) => {
      const q = latest[i];
      const last = q?.data?.last;
      // Only an answer fetched after the row appeared, about a deploy that
      // ended after the one it reports: the shared cache may still hold
      // what the app said before this deploy began.
      if (!last || last.status === "running" || q.dataUpdatedAt <= e.at) return;
      if (e.finishedAt && !(Date.parse(last.finishedAt) > Date.parse(e.finishedAt))) return;
      newer.set(e.app, { app: e.app, status: statusOf(q.data!), at: Date.now(), finishedAt: last.finishedAt });
    });
    if (newer.size === 0) return;
    setEnded((prev) => prev.map((e) => newer.get(e.app) ?? e));
    qc.invalidateQueries({ queryKey: appsKey });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- latestKey stands for latest and held
  }, [latestKey]);

  // Successes clear themselves.
  useEffect(() => {
    const ok = ended.filter((e) => e.status === "succeeded");
    if (ok.length === 0) return;
    const next = Math.min(...ok.map((e) => e.at)) + successLinger - Date.now();
    const t = setTimeout(() => setEnded((prev) => prev.filter((e) => e.status !== "succeeded" || Date.now() - e.at < successLinger)), Math.max(next, 0));
    return () => clearTimeout(t);
  }, [ended]);

  if (shown.length === 0 && ended.length === 0) return null;
  const sinceFetch = Math.max(0, now - dataUpdatedAt);
  const failed = ended.filter((e) => e.status === "failed").length;
  const title =
    shown.length > 0
      ? `Deploying ${shown.length === 1 ? shown[0].app : `${shown.length} apps`}`
      : failed > 0
        ? `${failed === 1 ? "A deploy" : `${failed} deploys`} failed`
        : "Deployed";

  return (
    <aside
      aria-label="Deploys"
      // Beside the sidebar at whatever width it has just now: a sheet on a
      // phone (so the tray keeps to the screen's edge), a rail when folded.
      // Collapsed, the tray is only as wide as its title.
      style={{ left: isMobile ? "1rem" : `calc(var(${sidebar === "expanded" ? "--sidebar-width" : "--sidebar-width-icon"}) + 1rem)` }}
      className={`fixed bottom-4 z-30 max-w-[calc(100vw-2rem)] overflow-hidden rounded-lg border border-veil-edge bg-fog-900 text-xs shadow-2xl shadow-black/40 transition-[left] duration-200 ease-linear motion-reduce:transition-none ${open ? "w-80" : "w-auto sm:max-w-80"}`}
    >
      <div className={`flex items-center gap-2 px-3 py-2 ${open ? "border-b border-hair" : ""}`}>
        {shown.length > 0 && <Spinner />}
        <span className="min-w-0 flex-1 truncate font-medium text-ink" aria-live="polite">{title}</span>
        <Hint text={open ? "Collapse" : "Expand"}>
          <button onClick={() => setOpen((o) => !o)} className="text-ink-muted hover:text-ink" aria-label={open ? "Collapse" : "Expand"} aria-expanded={open}>
            {open ? "▾" : "▸"}
          </button>
        </Hint>
        <Hint text={shown.length > 0 ? "Hide until the next deploy" : "Clear"}>
          <button
            onClick={() => {
              setClosedDeploys(new Set(live.map((d) => d.app)));
              setEnded([]);
            }}
            className="text-ink-muted hover:text-ink"
            aria-label={shown.length > 0 ? "Hide these deploys" : "Clear finished deploys"}
          >
            ✕
          </button>
        </Hint>
      </div>
      {open && queued.length > 0 && (
        <p className={`px-3 py-1.5 text-ink-muted ${running.length + ended.length > 0 ? "border-b border-hair" : ""}`} title={queued.map((d) => d.app).join(", ")}>
          {queued.length === 1 ? "1 app" : `${queued.length} apps`} waiting in the queue
        </p>
      )}
      {open && (
        <ul className="max-h-72 divide-y divide-divider/60 overflow-y-auto">
          {running.map((d) => {
            const p = progress(d.elapsedMs, d.typicalMs, sinceFetch);
            return (
              <li key={d.app} className="px-3 py-2">
                <div className="flex items-baseline gap-2">
                  <Link to={`/apps/${d.app}`} className="min-w-0 flex-1 truncate font-medium text-ink hover:text-ink">{d.app}</Link>
                  {p && <span className="shrink-0 text-ink-muted">{p.note}</span>}
                </div>
                <div
                  className="relative mt-1.5 h-1 overflow-hidden rounded-full bg-fog-800"
                  role="progressbar"
                  aria-label={`${d.app}: ${d.stage}`}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={p?.pct}
                >
                  {p ? (
                    <div className="h-full rounded-full bg-accent transition-[width] duration-500 ease-linear" style={{ width: `${p.pct}%` }} />
                  ) : (
                    <div className="absolute inset-y-0 w-2/5 animate-sweep rounded-full bg-accent" />
                  )}
                </div>
                <p className="mt-1 truncate text-ink-muted" title={d.stage}>{d.stage}</p>
              </li>
            );
          })}
          {ended.map((e) => (
            <li key={e.app} className="flex items-baseline gap-2 px-3 py-2">
              <Link to={`/apps/${e.app}`} className="min-w-0 flex-1 truncate font-medium text-ink hover:text-ink">{e.app}</Link>
              <span className={`shrink-0 ${e.status === "succeeded" ? "text-accent" : e.status === "unknown" ? "text-ink-muted" : "text-warn"}`}>
                {ENDED_LABELS[e.status]}
              </span>
              <Hint text="Dismiss">
                <button onClick={() => setEnded((prev) => prev.filter((x) => x.app !== e.app))} className="text-ink-muted hover:text-ink" aria-label={`Dismiss ${e.app}`}>✕</button>
              </Hint>
            </li>
          ))}
        </ul>
      )}
    </aside>
  );
}

const ENDED_LABELS: Record<Ended["status"], string> = {
  succeeded: "deployed",
  failed: "failed",
  cancelled: "cancelled",
  unknown: "finished",
};

function statusOf(s: DeployStatusResponse): Ended["status"] {
  const last = s.last;
  if (!last) return "unknown";
  if (last.status === "succeeded") return "succeeded";
  if (last.status === "failed") return /cancelled by /.test(last.logTail) ? "cancelled" : "failed";
  return "unknown";
}

// The bar's figure: elapsed against the app's usual deploy time, capped at
// 95% so a bar never reads as done while the deploy still runs. Null when
// there's nothing to measure against.
function progress(elapsedMs: number | undefined, typicalMs: number | undefined, sinceFetch: number) {
  if (!elapsedMs || !typicalMs) return null;
  const elapsed = elapsedMs + sinceFetch;
  const pct = Math.min(95, Math.max(2, (elapsed / typicalMs) * 100));
  const left = typicalMs - elapsed;
  const note = left > 0 ? `~${duration(left)} left` : "longer than usual";
  return { pct: Math.round(pct), note };
}

function duration(ms: number): string {
  const s = Math.ceil(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.round(s / 60);
  return `${m}m`;
}

// A clock that ticks while something is live, so the bar moves between polls.
function useNow(ticking: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!ticking) return;
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [ticking]);
  return now;
}
