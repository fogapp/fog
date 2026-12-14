// The errors tab: Flare's triage surface for one app. A group list with
// status filters, and a detail view with the stacktrace and lifecycle
// actions. The fleet-wide inbox (/errors) reuses the badges from here.

import { DevopOpinion } from "../../components/HandOffButton";
import InvestigateButton from "../../components/InvestigateButton";
import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  get, post,
  type ErrorEventDetail, type ErrorGroup, type ErrorGroupDetail,
  type SentryException, type SentryFrame,
} from "../../api";
import { ErrorLine, LoadError, Loading, phaseOf } from "../../components/Async";
import Button from "../../components/Button";
import { timeAgo, formatDateTime } from "../../lib/format";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/fog-ui/ui/dropdown-menu";
import { useFlash } from "../../lib/useFlash";
import { appsKey } from "../../lib/useApps";
import { inboxSummaryKey, useMarkViewed } from "../../lib/useInbox";
import { useErrorLine } from "../../lib/useErrorLine";
import { appErrorsKey, errorGroupKey, fleetErrorsKey } from "../../queries";
import { control } from "../../components/Field";
import { DataTable, type Column } from "@/fog-ui/fog/data-table";
import { useRowSelection } from "@/fog-ui/fog/table-state";
import { BulkBar as FogBulkBar } from "@/fog-ui/fog/table-toolbar";
import { TableFilterBar, TableFrame, type FilterField } from "@/fog-ui/fog/table-filter-bar";
import { applyConditions, type Condition } from "@/fog-ui/fog/table-engine";
import { useUrlConditions } from "../../lib/useUrlConditions";

const COLUMNS: Column<ErrorGroup>[] = [
  {
    key: "error",
    header: "Error",
    className: "overflow-hidden",
    cell: (g) => (
      <>
        <p className="truncate font-medium text-ink">{g.title}</p>
        <p className="mt-0.5 truncate text-xs text-ink-muted">{g.culprit || g.errorClass}</p>
      </>
    ),
  },
  { key: "status", header: "Status", className: "w-44", cell: (g) => <GroupBadges group={g} /> },
  { key: "events", header: "Events", numeric: true, className: "w-20 text-ink-muted", cell: (g) => `${g.eventsCount}×` },
  {
    key: "lastSeen",
    header: "Last seen",
    align: "right",
    className: "w-32 whitespace-nowrap",
    cellClassName: "text-xs text-ink-muted",
    cell: (g) => timeAgo(g.lastSeen),
  },
];

export function Errors({ name }: { name: string }) {
  // A ?g= param (from the fleet inbox) deep-links straight into a group.
  const [params, setParams] = useSearchParams();
  const selected = params.get("g") ? Number(params.get("g")) : null;
  // The list's filters stay in the URL beside ?g=, so "All errors" comes
  // back to the same view.
  const select = (id: number | null) =>
    setParams((prev) => {
      const next = new URLSearchParams(prev);
      if (id === null) next.delete("g");
      else next.set("g", String(id));
      return next;
    }, { replace: true });

  if (selected !== null && !Number.isNaN(selected)) {
    return <GroupDetail base={`/api/apps/${name}/errors`} id={selected} onBack={() => select(null)} />;
  }
  return <GroupList name={name} onSelect={select} />;
}

// The status filter is a condition on the strip. "status is X" is the
// server's to apply (it returns the newest 200 of that status); anything
// else — "is not", several statuses matched by any — reads the newest 200
// of every status and filters them here.
const STATUSES = ["open", "regressed", "resolved", "ignored"] as const;

const FIELDS: FilterField<ErrorGroup>[] = [
  {
    key: "status",
    label: "Status",
    kind: "choice",
    options: STATUSES.map((s) => ({ value: s, label: s })),
    value: (g) => g.status,
    blank: false,
  },
];

// Open is where triage starts, so it's where the page starts. Taking the
// filter off shows every status, and still says so in the URL.
const DEFAULTS = [{ field: "status", operator: "equals" as const, value: "open" }];

/** The server's ?status= for these conditions: one status the server can narrow to, or "" for all of them. */
function statusQuery(conditions: readonly Condition[], matchAll: boolean): string {
  const on = conditions.filter((c) => c.field === "status" && c.operator === "equals" && c.value);
  if (on.length !== 1 || (!matchAll && conditions.length > 1)) return "";
  return on[0]!.value;
}

function GroupList({ name, onSelect }: { name: string; onSelect: (id: number) => void }) {
  const filters = useUrlConditions({ fields: ["status"], defaults: DEFAULTS });
  const status = statusQuery(filters.conditions, filters.matchAll);
  const [q, setQ] = useState("");
  const [note, flash] = useFlash();
  const groups = useQuery({
    queryKey: [...appErrorsKey, name, status || "all"],
    queryFn: () => get<ErrorGroup[]>(`/api/apps/${name}/errors${status ? `?status=${status}` : ""}`),
    refetchInterval: 15000,
  });

  const all = groups.data;
  const rows = useMemo(
    () => search(applyConditions(all ?? [], FIELDS, filters.conditions, filters.matchAll), q, (g) => [g.title, g.culprit, g.errorClass]),
    [all, filters.conditions, filters.matchAll, q],
  );
  // Selection is kept to what's on screen, so a group that gets filtered
  // away — or resolved out of this list — can't be acted on from behind a
  // filter that no longer shows it.
  const shownIds = useMemo(() => rows.map((g) => String(g.id)), [rows]);
  const selection = useRowSelection(shownIds);
  const phase = phaseOf(groups, all?.length);
  const filtered = filters.conditions.length > 0 || Boolean(q.trim());
  const which = filters.conditions.length === 0 ? "" : status ? `${status} ` : "matching ";

  return (
    <TableFrame
      top="3.5rem" // under the page header (Layout), which sticks too
      toolbar={
        <TableFilterBar
          fields={FIELDS}
          {...filters}
          search={{ value: q, onChange: setQ, placeholder: "Search errors…" }}
          count={phase === "ready" || phase === "empty" ? rows.length : undefined}
          noun="error"
          actions={note ? <span role="status" className={`text-xs ${note.includes("failed") ? "text-warn" : "text-accent"}`}>{note}</span> : null}
        />
      }
      bulk={
        <BulkBar
          ids={selection.selected.map(Number)}
          urlFor={(id) => `/api/apps/${name}/errors/${id}`}
          onClear={selection.clear}
          onResult={flash}
        />
      }
    >
      {phase === "error" ? (
        <div className="p-3">
          <LoadError label="Couldn't load errors." error={groups.error} onRetry={() => groups.refetch()} />
        </div>
      ) : (
        <DataTable
          caption="Error groups"
          columns={COLUMNS}
          rows={rows}
          rowKey={(g) => String(g.id)}
          onRowClick={(g) => onSelect(g.id)}
          loading={phase === "loading"}
          selection={{ ...selection, rowLabel: (g) => `Select ${g.title}`, allLabel: "Select all errors" }}
          filtered={filtered}
          empty={
            <>
              <p>No errors reported.</p>
              <p className="mt-1 text-sm">
                Reports arrive automatically once the app includes the flare gem (or any Sentry SDK pointed at its
                FLARE_DSN).
              </p>
            </>
          }
          noMatch={q.trim() ? `No ${which}errors match “${q.trim()}”.` : `No ${which}errors.`}
          fixed
          tableClassName="text-cell"
        />
      )}
    </TableFrame>
  );
}

// ---- pieces both error tables use ----

/** Case-insensitive substring match across the fields a row is searched by. */
export function search<T>(rows: T[], q: string, fields: (row: T) => (string | undefined)[]): T[] {
  const needle = q.trim().toLowerCase();
  if (!needle) return rows;
  return rows.filter((r) => fields(r).some((f) => f?.toLowerCase().includes(needle)));
}

export function RowCheck({ id, sel, onChange }: {
  id: number; sel: ReadonlySet<number>; onChange: (s: ReadonlySet<number>) => void;
}) {
  return (
    <input
      type="checkbox"
      checked={sel.has(id)}
      aria-label="Select this error"
      onChange={(e) => {
        const next = new Set(sel);
        if (e.target.checked) next.add(id);
        else next.delete(id);
        onChange(next);
      }}
    />
  );
}

export function SelectAll<T extends { id: number }>({ rows, sel, onChange }: {
  rows: T[]; sel: ReadonlySet<number>; onChange: (s: ReadonlySet<number>) => void;
}) {
  const picked = rows.filter((r) => sel.has(r.id)).length;
  return (
    <input
      type="checkbox"
      aria-label="Select all errors"
      checked={picked > 0 && picked === rows.length}
      // Some-but-not-all is its own state: the box must not read as "none
      // selected" while three rows are.
      ref={(el) => { if (el) el.indeterminate = picked > 0 && picked < rows.length; }}
      onChange={(e) => onChange(e.target.checked ? new Set(rows.map((r) => r.id)) : new Set())}
    />
  );
}

const BULK = [
  { action: "resolve", label: "Resolve", done: "resolved", body: { nextDeploy: false } },
  { action: "ignore", label: "Ignore", done: "ignored", body: {} },
  { action: "unresolve", label: "Reopen", done: "reopened", body: {} },
] as const;

// Flare has no bulk endpoint — each group is its own POST — so the bar counts
// what actually came back rather than announcing a clean sweep and leaving
// you to discover otherwise. A partial failure keeps the selection so the
// same click can be repeated on what's left.
export function BulkBar({ ids, urlFor, actions, onClear, onResult }: {
  ids: number[];
  urlFor: (id: number) => string;
  actions?: (typeof BULK)[number]["action"][];
  onClear: () => void;
  onResult: (note: string) => void;
}) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState("");

  async function run(action: string, body: unknown, done: string) {
    setBusy(action);
    onResult("");
    const results = await Promise.allSettled(ids.map((id) => post(`${urlFor(id)}/${action}`, body)));
    const failed = results.filter((r) => r.status === "rejected").length;
    await Promise.all([
      qc.invalidateQueries({ queryKey: appErrorsKey }),
      qc.invalidateQueries({ queryKey: fleetErrorsKey }),
      qc.invalidateQueries({ queryKey: errorGroupKey }),
      qc.invalidateQueries({ queryKey: appsKey }),
      qc.invalidateQueries({ queryKey: inboxSummaryKey }),
    ]);
    setBusy("");
    if (failed === 0) {
      onResult(`${ids.length} ${done}`);
      onClear();
    } else {
      onResult(`${ids.length - failed} of ${ids.length} ${done} — ${failed} failed`);
    }
  }

  return (
    <FogBulkBar count={ids.length} onClear={onClear} className="border-hair bg-fog-800/40 px-3">
      {BULK.filter((b) => !actions || actions.includes(b.action)).map((b) => (
        <Button key={b.action} size="sm" onClick={() => run(b.action, b.body, b.done)} disabled={!!busy}>
          {busy === b.action ? "…" : b.label}
        </Button>
      ))}
    </FogBulkBar>
  );
}

// Status + severity as pills. Regressed gets the loudest treatment: it's the
// state that means "you thought this was fixed".
export function GroupBadges({ group }: { group: ErrorGroup }) {
  const status: Record<string, string> = {
    open: "bg-warn/10 text-warn",
    regressed: "bg-warn/10 text-ink-muted ring-1 ring-warn/40",
    resolved: "bg-accent/10 text-accent",
    ignored: "bg-fog-700/50 text-ink-muted",
  };
  return (
    <span className="flex flex-wrap items-center gap-1">
      <span className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${status[group.status]}`}>
        {group.status}
      </span>
      {group.unhandled && (
        <span className="rounded-full bg-warn/10 px-2 py-0.5 text-[10px] font-medium text-warn">
          crash
        </span>
      )}
    </span>
  );
}

// GroupDetail is shared between the per-app tab (base=/api/apps/x/errors)
// and the fleet inbox (base=/api/errors — the only route to peer-relayed
// groups, whose apps have no local namespace).
// onBack draws the "all errors" link. The Inbox's split pane has the list
// beside it and needs no such link, so it leaves it off.
export function GroupDetail({ base, id, onBack }: { base: string; id: number; onBack?: () => void }) {
  const qc = useQueryClient();
  const err = useErrorLine();
  const [eventId, setEventId] = useState<number | null>(null);

  useMarkViewed("errors", id);
  const detail = useQuery({
    queryKey: [...errorGroupKey, base, id],
    queryFn: () => get<ErrorGroupDetail>(`${base}/${id}`),
    refetchInterval: 15000,
  });

  // Refresh everything that quotes this group — the list, the badges, the
  // notice count — and only report success once they have.
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: appErrorsKey }),
      qc.invalidateQueries({ queryKey: errorGroupKey }),
      qc.invalidateQueries({ queryKey: fleetErrorsKey }),
      qc.invalidateQueries({ queryKey: appsKey }),
      qc.invalidateQueries({ queryKey: inboxSummaryKey }),
    ]);
  const act = useMutation({
    mutationFn: ({ action, body }: { action: string; body?: unknown }) =>
      post(`${base}/${id}/${action}`, body ?? {}),
    onMutate: err.clear,
    onSuccess: () => refresh(),
    onError: err.fail("Action failed"),
  });

  if (!detail.data) {
    return detail.isError ? (
      <LoadError label="Couldn't load this error." error={detail.error} onRetry={() => detail.refetch()} />
    ) : (
      <Loading label="Loading error…" />
    );
  }
  const g = detail.data.group;
  const events = detail.data.events;
  const currentEventID = eventId ?? events[0]?.id ?? null;
  const busy = act.isPending;

  return (
    <div className="space-y-5">
      {onBack && (
        <button onClick={onBack} className="text-sm text-ink-muted hover:text-ink">
          ← All errors
        </button>
      )}

      <div className="space-y-2">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 className="break-words text-lg font-semibold text-ink">{g.title}</h2>
            <p className="mt-0.5 text-sm text-ink-muted">{g.culprit || g.errorClass}</p>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {(g.status === "open" || g.status === "regressed") && !!g.appId && (
              <InvestigateButton source={`error:${g.id}`} app={g.appName} devop={detail.data.devop} />
            )}
            {(g.status === "open" || g.status === "regressed") && (
              <>
                <Button size="sm" onClick={() => act.mutate({ action: "resolve", body: { nextDeploy: true } })} disabled={busy}>
                  Resolve in next deploy
                </Button>
                <Button size="sm" onClick={() => act.mutate({ action: "resolve", body: { nextDeploy: false } })} disabled={busy}>
                  Resolve
                </Button>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button size="sm" disabled={busy}>
                      Ignore ▾
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-48">
                    {[
                      { label: "Forever", body: {} },
                      { label: "For 24 hours", body: { forHours: 24 } },
                      { label: "For 7 days", body: { forHours: 168 } },
                      { label: "Until 100 more events", body: { untilCount: g.eventsCount + 100 } },
                    ].map((o) => (
                      <DropdownMenuItem key={o.label} onSelect={() => act.mutate({ action: "ignore", body: o.body })}>
                        {o.label}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuContent>
                </DropdownMenu>
              </>
            )}
            {(g.status === "resolved" || g.status === "ignored") && (
              <Button size="sm" onClick={() => act.mutate({ action: "unresolve" })} disabled={busy}>
                Reopen
              </Button>
            )}
          </div>
        </div>
        {!!g.appId && <DevopOpinion source={`error:${g.id}`} />}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-ink-muted">
          <GroupBadges group={g} />
          <span className="tabular-nums text-ink-muted">{g.eventsCount}× total</span>
          <span>first {timeAgo(g.firstSeen)}</span>
          <span>last {timeAgo(g.lastSeen)}</span>
          {g.lastRelease && <span className="font-mono">on {g.lastRelease.slice(0, 12)}</span>}
          {detail.data?.localRelease && g.lastRelease && (
            <span className="font-mono">
              {detail.data.localRelease.startsWith(g.lastRelease) || g.lastRelease.startsWith(detail.data.localRelease)
                ? "same release as yours"
                : `yours runs ${detail.data.localRelease.slice(0, 12)}`}
            </span>
          )}
          {g.status === "resolved" && g.resolvedRelease && (
            <span className="font-mono">resolved as of {g.resolvedRelease.slice(0, 12)}</span>
          )}
          {g.status === "ignored" && g.ignoredUntil && <span>ignored until {formatDateTime(g.ignoredUntil)}</span>}
          {g.status === "ignored" && (g.ignoreUntilCount ?? 0) > 0 && (
            <span>ignored until {g.ignoreUntilCount} events</span>
          )}
        </div>
        <ErrorLine error={err.error} />
      </div>

      {events.length > 1 && (
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-ink-muted">
            {events.length} stored occurrence{events.length === 1 ? "" : "s"}:
          </span>
          <select
            value={currentEventID ?? undefined}
            onChange={(e) => setEventId(Number(e.target.value))}
            className={control}
          >
            {events.map((e) => (
              <option key={e.id} value={e.id}>
                {formatDateTime(e.receivedAt)}
                {e.release ? ` · ${e.release.slice(0, 12)}` : ""}
              </option>
            ))}
          </select>
        </div>
      )}

      {currentEventID !== null ? (
        <EventView base={base} groupId={id} eventId={currentEventID} />
      ) : (
        <p className="text-sm text-ink-muted">
          No stored occurrences — payloads for this group have aged out; the counters above are
          still complete.
        </p>
      )}
    </div>
  );
}

function EventView({ base, groupId, eventId }: { base: string; groupId: number; eventId: number }) {
  const ev = useQuery({
    queryKey: ["error-event", base, eventId],
    queryFn: () => get<ErrorEventDetail>(`${base}/${groupId}/events/${eventId}`),
    staleTime: Infinity, // stored payloads never change
  });
  if (!ev.data) {
    return ev.isError ? (
      <LoadError label="Couldn't load this occurrence." error={ev.error} onRetry={() => ev.refetch()} />
    ) : (
      <Loading label="Loading occurrence…" />
    );
  }
  const p = ev.data.payload;
  const chain: SentryException[] = Array.isArray(p.exception) ? p.exception : (p.exception?.values ?? []);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-muted">
        <span>{formatDateTime(ev.data.receivedAt)}</span>
        {ev.data.environment && <span>{ev.data.environment}</span>}
        {ev.data.release && <span className="font-mono">{ev.data.release.slice(0, 12)}</span>}
        {p.server_name && <span>{String(p.server_name)}</span>}
        {p.request?.method && p.request?.url && (
          <span className="font-mono">
            {String(p.request.method)} {String(p.request.url)}
          </span>
        )}
      </div>

      {chain.length === 0 ? (
        <p className="rounded-lg border border-veil-edge bg-veil p-3 font-mono text-sm text-ink-muted">
          {typeof p.message === "string" ? p.message : p.message?.formatted ?? "(no exception data)"}
        </p>
      ) : (
        // Root cause first in the payload; the crash — the interesting end —
        // is shown first here.
        [...chain].reverse().map((ex, i) => (
          <ExceptionView key={i} ex={ex} nested={i > 0} />
        ))
      )}
    </div>
  );
}

function ExceptionView({ ex, nested }: { ex: SentryException; nested: boolean }) {
  const frames = ex.stacktrace?.frames ?? [];
  return (
    <div className="overflow-hidden rounded-lg border border-veil-edge bg-veil">
      <div className="border-b border-hair px-4 py-2.5">
        <p className="font-mono text-sm text-ink">
          {nested && <span className="text-ink-muted">caused by </span>}
          <span className="font-semibold">{ex.type ?? "Error"}</span>
          {ex.value && <span className="text-ink-muted">: {ex.value}</span>}
        </p>
      </div>
      {frames.length > 0 && <StackTrace frames={frames} />}
    </div>
  );
}

// Frames arrive oldest-call-first; display newest-first with library frames
// folded, the way every tracker renders it. Folded frames stay one click
// away — hiding them entirely would misrepresent the stack.
function StackTrace({ frames }: { frames: SentryFrame[] }) {
  const display = [...frames].reverse();
  const rows: { frame: SentryFrame; idx: number }[][] = [];
  // Partition into alternating runs of in-app and library frames.
  for (const [idx, frame] of display.entries()) {
    const last = rows[rows.length - 1];
    const inApp = frame.in_app === true;
    if (last && (last[0].frame.in_app === true) === inApp) last.push({ frame, idx });
    else rows.push([{ frame, idx }]);
  }
  return (
    <div className="divide-y divide-divider/60 font-mono text-xs">
      {rows.map((run, i) =>
        run[0].frame.in_app === true ? (
          run.map(({ frame, idx }) => <FrameView key={idx} frame={frame} />)
        ) : (
          <FoldedFrames key={`lib-${i}`} frames={run.map((r) => r.frame)} />
        ),
      )}
    </div>
  );
}

function FoldedFrames({ frames }: { frames: SentryFrame[] }) {
  const [open, setOpen] = useState(false);
  return (
    <div>
      <button
        onClick={() => setOpen(!open)}
        className="block w-full px-4 py-1.5 text-left text-ink-muted hover:bg-hover hover:text-ink-muted"
      >
        {open ? "▾" : "▸"} {frames.length} library frame{frames.length === 1 ? "" : "s"}
      </button>
      {open && frames.map((f, i) => <FrameView key={i} frame={f} dim />)}
    </div>
  );
}

function FrameView({ frame, dim }: { frame: SentryFrame; dim?: boolean }) {
  const [open, setOpen] = useState(false);
  const hasContext = !!frame.context_line;
  const file = frame.filename || frame.abs_path || "?";
  return (
    <div className={dim ? "opacity-60" : ""}>
      <button
        onClick={() => hasContext && setOpen(!open)}
        className={`block w-full px-4 py-1.5 text-left ${hasContext ? "hover:bg-hover" : "cursor-default"}`}
      >
        <span className="text-ink">{file}</span>
        {frame.lineno !== undefined && <span className="text-ink-muted">:{frame.lineno}</span>}
        {frame.function && (
          <span className="text-ink-muted">
            {" "}in <span className="text-ink-muted">{frame.function}</span>
          </span>
        )}
        {hasContext && <span className="ml-1.5 text-ink-muted">{open ? "▾" : "▸"}</span>}
      </button>
      {open && hasContext && <SourceContext frame={frame} />}
    </div>
  );
}

function SourceContext({ frame }: { frame: SentryFrame }) {
  const pre = frame.pre_context ?? [];
  const post = frame.post_context ?? [];
  const start = (frame.lineno ?? 0) - pre.length;
  const lines = [
    ...pre.map((l, i) => ({ no: start + i, text: l, hot: false })),
    { no: frame.lineno ?? 0, text: frame.context_line ?? "", hot: true },
    ...post.map((l, i) => ({ no: (frame.lineno ?? 0) + 1 + i, text: l, hot: false })),
  ];
  return (
    <pre className="overflow-x-auto border-y border-hair bg-code py-1 text-[11px] leading-5">
      {lines.map((l) => (
        <div key={l.no} className={l.hot ? "bg-warn/10 text-warn" : "text-ink-muted"}>
          <span className="inline-block w-12 select-none pr-3 text-right text-ink-muted">{l.no}</span>
          {l.text}
        </div>
      ))}
    </pre>
  );
}
