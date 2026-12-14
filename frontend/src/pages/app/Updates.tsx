// The Updates tab: a deploy in progress, with its log, then where this app
// has been; beside them, how it handles new versions and what's newer. Two questions sit here — "should fog do this for me" and "get me
// off this version" — and both are answered without leaving the tab.
//
// Every row is a deploy fog performed and recorded, never a reading of the
// image tag: a tag moves, so the tag says what is newest, not what this app
// is running. An app whose last deploy predates that record has no rows and
// says so, rather than showing a list that would be a guess.
//
// Deploys that didn't land a version — failed, or called off — sit among
// the versions by time, and every row opens the output of its deploy: what
// went wrong is read on the same page as the way back from it.
//
// Under the versions, every recent deploy of this app — the config saves
// and redeploys that didn't change the version as well as the ones that did.

import { Fragment, useEffect, useRef, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  get, post,
  type AppDetail as AppDetailT, type AppStatus, type AppVersion, type AppVersionsResponse,
  type DeployDetail, type DeployRecord, type DeployStatusResponse, type FailedDeploy,
} from "../../api";
import CancelDeploy from "../../components/CancelDeploy";
import { LoadError, Loading, Spinner, errorText } from "../../components/Async";
import Button from "../../components/Button";
import Modal from "../../components/Modal";
import Toggle from "../../components/Toggle";
import { timeAgo } from "../../lib/format";
import { toneClass } from "../../lib/updates";
import { Group, Head, Pill, Row, Table, Veil, whenShort } from "./cockpit";
import type { AppActions } from "./Actions";
import { appKey, appVersionsKey } from "../../lib/useAppData";
import { useSnapshotsBeforeUpdate } from "../../lib/backupPolicy";

// What the toggle means in each direction. Off is "notify", not "manual":
// an operator turning off *automatic* updates is asking fog to stop acting,
// not to stop looking — a switch that also silenced the news would read as
// broken the first time an update went unmentioned for a month.
const AUTO = "auto";
const OFF = "notify";

export function Updates({ name, detail, status, actions, deployStatus, onUpdate, onRollback }: {
  name: string;
  detail: AppDetailT;
  status?: AppStatus;
  actions: AppActions;
  // The page's one deploy-status poll: a running deploy's log heads the tab.
  deployStatus?: DeployStatusResponse;
  // Both verbs confirm first, in a dialog that says what fog is about to do
  // — the same one the standing column opens, so "Update" means the same
  // thing wherever it is pressed.
  // true when Shift was held: the dialog opens with the snapshot left out.
  onUpdate: (skipSnapshot: boolean) => void;
  onRollback: (v: AppVersion) => void;
}) {
  const qc = useQueryClient();
  const snap = useSnapshotsBeforeUpdate(detail.spec);
  // The one row whose deploy output is open, by its deploy id.
  const [openLog, setOpenLog] = useState<number | null>(null);
  const versions = useQuery({
    queryKey: appVersionsKey(name),
    queryFn: () => get<AppVersionsResponse>(`/api/apps/${name}/versions`),
  });

  const policy = useMutation({
    mutationFn: (p: string) => post(`/api/apps/${name}/update-policy`, { policy: p }),
    // The spec carries the policy, so the app query is refetched too — and
    // awaited, so the switch settles into the state the server stored
    // rather than the state it was clicked into.
    onSuccess: () => Promise.all([
      qc.invalidateQueries({ queryKey: appKey(name) }),
      qc.invalidateQueries({ queryKey: appVersionsKey(name) }),
    ]),
  });

  if (!versions.data) {
    return versions.isError
      ? <LoadError label={`Couldn't load ${name}'s versions.`} error={versions.error} onRetry={() => versions.refetch()} />
      : <Loading label="Loading versions…" />;
  }
  const v = versions.data;
  const isGit = v.source === "git";
  const busy = actions.updating || actions.checking || !actions.ready;

  const current = deployStatus?.current;
  const deploying = !!current?.running;

  // Two columns: the deploy running now and the versions fog has run on
  // the left; the standing settings — whether fog updates on its own, and
  // what's newer — on the right. Neither of those needs a heading.
  return (
    <div className="grid gap-x-10 gap-y-9 lg:grid-cols-[minmax(0,1fr)_300px]">
      <aside className="order-2 space-y-6">
        <div>
          <Toggle
            checked={v.policy === AUTO}
            disabled={policy.isPending}
            onChange={(on) => policy.mutate(on ? AUTO : OFF)}
            label="Update automatically"
          />
          <p className="mt-2 text-hint text-ink-muted">{policyLine(name, v.policy, isGit, detail, snap)}</p>
          {policy.isError && <p className="mt-2 text-hint text-warn">{errorText(policy.error, "Couldn't change the policy")}</p>}
          {v.policy === "manual" && (
            <button
              type="button"
              disabled={policy.isPending}
              onClick={() => policy.mutate(OFF)}
              className="mt-2 text-hint text-accent hover:text-accent-hover disabled:opacity-50"
            >
              Tell me when there's a new version
            </button>
          )}
        </div>
        <Available name={name} v={v} isGit={isGit} status={status} actions={actions} busy={busy} onUpdate={onUpdate} />
      </aside>

      <div className="order-1 min-w-0">
        {deploying && current && (
          <Group first title="Deploying" right={<CancelDeploy name={name} stage={current.stage} />}>
            <Veil className="border-accent/30 bg-accent/[.07] px-4 py-3">
              <p className="flex items-center gap-2 text-cell text-ink">
                <Spinner />
                {current.stage || "working"}…
              </p>
              <pre className="mt-2 max-h-96 overflow-y-auto rounded border border-hair bg-code p-2 font-mono text-xs text-ink-muted">{current.log || "starting…"}</pre>
            </Veil>
          </Group>
        )}

        <Group
          first={!deploying}
          title="Versions"
          right={ <span className="text-hint text-ink-muted">{isGit ? "commits fog built" : "images fog deployed"}</span>}
        >
          {v.versions.length === 0 && v.failed.length === 0 ? (
            <Veil className="px-4 py-5 text-hint text-ink-muted">
              Fog hasn't recorded a version for {name} yet — its next deploy starts this list, and there is nothing
              to roll back to until then.
            </Veil>
          ) : (
            <Table>
              <Head cols={COLS}>
                <span>When</span>
                <span>{isGit ? "Commit" : "Digest"}</span>
                <span>By</span>
                <span />
              </Head>
              {timeline(v).map((e) => {
                const id = e.kind === "version" ? e.row.deployId : e.row.id;
                const open = !!id && openLog === id;
                const toggle = () => setOpenLog(open ? null : id ?? null);
                return (
                  <Fragment key={e.kind === "version" ? `v:${e.row.ref}` : `f:${e.row.id}`}>
                    {e.kind === "version" ? (
                      <VersionRow row={e.row} busy={busy} logOpen={open} onLog={toggle} onRollback={() => onRollback(e.row)} />
                    ) : (
                      <FailedRow row={e.row} logOpen={open} onLog={toggle} />
                    )}
                    {open && id && <DeployLog name={name} id={id} />}
                  </Fragment>
                );
              })}
            </Table>
          )}
          <p className="mt-3 text-hint text-ink-muted">
            Rolling back redeploys {name} on that {isGit ? "commit" : "image"}, keeping its current configuration.
            {snap && " A snapshot is taken first."}
            {v.policy === AUTO && " Automatic updates are turned off, so the newer version isn't put straight back."}
          </p>
        </Group>

        <Deploys name={name} deploys={detail.deploys} />
      </div>
    </div>
  );
}

const COLS = "minmax(0,1fr) 150px 130px auto";

// "9 days ago" is worth saying beside a date; "9/1/2026" is not — timeAgo
// falls back to the locale date once "ago" stops being useful, and printing
// that beside the date it already sits next to says the same thing twice.
function relative(iso: string): string {
  const rel = timeAgo(iso);
  return /ago$|^just now$/.test(rel) ? rel : "";
}

type Entry = { kind: "version"; at: string; row: AppVersion } | { kind: "failed"; at: string; row: FailedDeploy };

// Versions and failures as one list, newest first. Both are RFC 3339 UTC
// from the server, so they sort as strings.
function timeline(v: AppVersionsResponse): Entry[] {
  const out: Entry[] = [
    ...v.versions.map((row) => ({ kind: "version" as const, at: row.at, row })),
    ...v.failed.map((row) => ({ kind: "failed" as const, at: row.at, row })),
  ];
  return out.sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0));
}

// The row's "Log" toggle. A version recorded before fog linked versions to
// their deploys has none to open, and one whose output retention has since
// emptied says so rather than offering an empty box.
function LogToggle({ has, open, onClick, gone }: { has: boolean; open: boolean; onClick: () => void; gone?: boolean }) {
  if (!has) {
    return gone ? <span className="text-hint text-ink-faint" title="Fog no longer keeps this deploy's output">no log</span> : null;
  }
  return (
    <button type="button" onClick={onClick} aria-expanded={open} className="text-hint text-ink-muted hover:text-ink">
      {open ? "Hide log" : "Log"}
    </button>
  );
}

function VersionRow({ row, busy, logOpen, onLog, onRollback }: {
  row: AppVersion; busy: boolean; logOpen: boolean; onLog: () => void; onRollback: () => void;
}) {
  return (
    <Row cols={COLS}>
      <span className="min-w-0 text-ink-muted">
        {whenShort(row.at)}
        {relative(row.at) && <span className="text-ink-faint"> · {relative(row.at)}</span>}
        {row.deploys && row.deploys > 1 ? (
          <span className="text-ink-faint" title={`first deployed ${whenShort(row.firstAt ?? row.at)}`}>
            {" "}· deployed {row.deploys}×
          </span>
        ) : null}
      </span>
      <span className="truncate font-mono text-ink" title={row.image || row.ref}>{row.short}</span>
      <span className="truncate text-ink-muted" title={`config revision ${row.rev}`}>{row.actor || "—"}</span>
      <span className="flex items-center justify-end gap-3">
        <LogToggle has={!!row.deployId && !!row.hasLog} gone={!!row.deployId} open={logOpen} onClick={onLog} />
        {row.current ? (
          <Pill tone="ok">Running</Pill>
        ) : (
          <Button size="sm" variant="secondary" disabled={busy} onClick={onRollback}>Roll back</Button>
        )}
      </span>
    </Row>
  );
}

// A deploy that didn't land: when, why in its own words, and its output.
// It has no version to name — it never got as far as running one — so the
// version column says what happened instead.
function FailedRow({ row, logOpen, onLog }: { row: FailedDeploy; logOpen: boolean; onLog: () => void }) {
  const failed = row.status === "failed";
  return (
    <Row cols={COLS} tone={failed ? "warn" : undefined}>
      <span className="min-w-0 text-ink-muted">
        {whenShort(row.at)}
        {relative(row.at) && <span className="text-ink-faint"> · {relative(row.at)}</span>}
        {row.reason && (
          <span className={`block truncate text-hint ${failed ? "text-warn" : "text-ink-faint"}`} title={row.reason}>
            {row.reason}
          </span>
        )}
      </span>
      <span title={`config revision ${row.rev}`}>
        <Pill tone={failed ? "warn" : "neutral"}>{failed ? "Deploy failed" : "Cancelled"}</Pill>
      </span>
      <span className="truncate text-ink-muted">{row.actor || "—"}</span>
      <span className="flex items-center justify-end gap-3">
        <LogToggle has={row.hasLog} gone open={logOpen} onClick={onLog} />
      </span>
    </Row>
  );
}

const DEPLOY_COLS = "minmax(0,1fr) 110px 70px 130px auto";

const DEPLOY_PILL: Record<string, { tone: "ok" | "warn" | "neutral"; label: string }> = {
  succeeded: { tone: "ok", label: "Succeeded" },
  failed: { tone: "warn", label: "Failed" },
  cancelled: { tone: "neutral", label: "Cancelled" },
  running: { tone: "neutral", label: "Running" },
};

// Every deploy fog ran for this app, newest first — not only the ones that
// moved the version: a config save, a restart-to-redeploy and a rollback
// are deploys too. The app detail carries the most recent twenty; older
// ones have been pruned or are on the way out, so the list says how far
// back it reaches rather than implying it is the whole life of the app.
function Deploys({ name, deploys }: { name: string; deploys: DeployRecord[] }) {
  const [openLog, setOpenLog] = useState<number | null>(null);
  return (
    <Group
      title="Deploys"
      right={deploys.length > 0 && <span className="text-hint text-ink-muted">the last {deploys.length}</span>}
    >
      {deploys.length === 0 ? (
        <Veil className="px-4 py-5 text-hint text-ink-muted">No deploys yet.</Veil>
      ) : (
        <Table>
          <Head cols={DEPLOY_COLS}>
            <span>Started</span>
            <span>Result</span>
            <span>Took</span>
            <span>By</span>
            <span />
          </Head>
          {deploys.map((d) => {
            const open = openLog === d.id;
            const pill = DEPLOY_PILL[d.status] ?? { tone: "neutral" as const, label: d.status };
            return (
              <Fragment key={d.id}>
                <Row cols={DEPLOY_COLS} tone={d.status === "failed" ? "warn" : undefined}>
                  <span className="min-w-0 text-ink-muted">
                    {whenShort(d.startedAt)}
                    {relative(d.startedAt) && <span className="text-ink-faint"> · {relative(d.startedAt)}</span>}
                  </span>
                  <span title={`config revision ${d.rev}`}>
                    {d.status === "running" ? (
                      <span className="flex items-center gap-1.5 text-hint text-ink-muted"><Spinner />running</span>
                    ) : (
                      <Pill tone={pill.tone}>{pill.label}</Pill>
                    )}
                  </span>
                  <span className="text-ink-muted">{took(d.startedAt, d.finishedAt)}</span>
                  <span className="truncate text-ink-muted">{d.actor || "—"}</span>
                  <span className="flex items-center justify-end gap-3">
                    {d.status !== "running" && (
                      <LogToggle has={!!d.log} gone open={open} onClick={() => setOpenLog(open ? null : d.id)} />
                    )}
                  </span>
                </Row>
                {open && <DeployLog name={name} id={d.id} />}
              </Fragment>
            );
          })}
        </Table>
      )}
    </Group>
  );
}

// How long a finished deploy ran, to the second under a minute.
function took(start: string, end?: string): string {
  if (!end) return "—";
  const s = Math.round((Date.parse(end) - Date.parse(start)) / 1000);
  if (!Number.isFinite(s) || s < 0) return "—";
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  return m < 60 ? `${m}m ${s % 60}s` : `${Math.floor(m / 60)}h ${m % 60}m`;
}

// One deploy's whole output, fetched when opened. A failure's cause is at
// the end, so the box opens scrolled to the bottom; fog's reading of the
// failure, when it has one, sits above it.
function DeployLog({ name, id }: { name: string; id: number }) {
  const q = useQuery({
    queryKey: ["app", name, "deploy", id],
    queryFn: () => get<DeployDetail>(`/api/apps/${name}/deploys/${id}`),
    // A finished deploy's log never changes.
    staleTime: Infinity,
  });
  const pre = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (pre.current) pre.current.scrollTop = pre.current.scrollHeight;
  }, [q.data]);
  return (
    <div className="border-b border-divider py-3 pl-3.5 pr-2.5">
      {q.isError ? (
        <LoadError label="Couldn't load this deploy's output." error={q.error} onRetry={() => q.refetch()} />
      ) : !q.data ? (
        <Loading label="Loading the log…" />
      ) : (
        <>
          {q.data.diagnosis && (
            <div className="mb-2 text-hint">
              <p className="text-warn">{q.data.diagnosis.title}</p>
              <p className="text-ink-muted">{q.data.diagnosis.fix}</p>
            </div>
          )}
          <p className="mb-1.5 text-hint text-ink-faint">
            Config revision {q.data.rev}
            {q.data.finishedAt && <> · finished {whenShort(q.data.finishedAt)}</>}
          </p>
          <pre ref={pre} className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded border border-hair bg-code p-2 font-mono text-xs text-ink-muted">
            {q.data.log || "This deploy wrote no output."}
          </pre>
        </>
      )}
    </div>
  );
}

// The band above the list: what the last check found, said as what it
// actually found. A check that couldn't compare anything is its own answer
// — never "up to date" — and the time it ran is on screen beside it, so a
// verdict from last week can't pass for one from this morning.
function Available({ name, v, isGit, status, actions, busy, onUpdate }: {
  name: string; v: AppVersionsResponse; isGit: boolean; status?: AppStatus; actions: AppActions;
  busy: boolean; onUpdate: (skipSnapshot: boolean) => void;
}) {
  const available = v.updateAvailable;
  const checked = v.checkedAt ? `Checked ${timeAgo(v.checkedAt)}` : "Not checked yet";
  return (
    <Veil className={`px-4 py-4 ${available ? "border-accent/30 bg-accent/[.07]" : ""}`}>
      {available ? (
        <p className="text-cell text-accent">
          {v.available ? <><span className="font-mono">{v.available}</span> is available</> : "A new version is available"}
          {isGit ? " on the branch" : " from the registry"}
        </p>
      ) : !v.comparable ? (
        <p className="text-cell text-ink-muted">
          {isGit
            ? "Nothing to compare yet — this app hasn't been deployed from its repository."
            : "Nothing to compare yet — this app hasn't been deployed from its image."}
        </p>
      ) : (
        <p className="text-cell text-ink">No newer version — {name} is up to date.</p>
      )}
      <p className="mt-1 text-hint text-ink-muted">
        {v.current
          ? <>Running <span className="font-mono">{shortOf(v)}</span></>
          : "Fog hasn't recorded which version is running — the next deploy records it."}
      </p>
      <p className="mt-1 text-hint text-ink-faint">{checked}</p>
      {actions.verdict && (
        <p role="status" className={`mt-1 text-hint ${toneClass[actions.verdict.tone]}`}>{actions.verdict.text}</p>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        {available && (
          <Button size="sm" variant="primary" disabled={busy} onClick={(e) => onUpdate(e.shiftKey)}>
            {actions.updating ? "Updating…" : "Update now"}
          </Button>
        )}
        <Button size="sm" variant="secondary" disabled={actions.checking || actions.updating} onClick={actions.check}>
          {actions.checking ? "Checking…" : "Check now"}
        </Button>
        {actions.checking && <Spinner />}
      </div>
      {status?.updateAvailable && !available && (
        <p className="mt-3 text-hint text-ink-muted">The app list still shows an update for {name}; check now to settle it.</p>
      )}
    </Veil>
  );
}

function shortOf(v: AppVersionsResponse): string {
  const row = v.versions.find((x) => x.current);
  return row?.short ?? v.current?.slice(0, 12) ?? "";
}

// One sentence saying exactly what the stored policy does. "manual" has no
// switch position of its own — it reads as off, and says what it really is,
// because an app that fog checks but never mentions is a state an operator
// should be able to see rather than infer from silence.
function policyLine(name: string, policy: string, isGit: boolean, detail: AppDetailT, snapshots: boolean): string {
  const source = isGit ? `a new commit lands on ${detail.spec.source.branch || "main"}` : "the image tag moves";
  if (policy === "auto") {
    const snap = snapshots ? "snapshots it, " : "";
    return `On — when ${source}, fog ${snap}deploys the new version and checks it comes up healthy. It tells you either way.`;
  }
  if (policy === "notify") {
    return `Off — fog checks, and tells you when ${source}. You decide when ${name} updates.`;
  }
  return `Off — fog checks when ${source}, but says nothing about it. You'll only see it here and on the app's badge.`;
}

// The rollback dialog. It says the one thing the operator cannot see from
// the list: fog puts the old *version* back, not the old data. A newer
// version that migrated this app's database has already changed data the
// old one may not read, and the way back from that is the snapshot — so the
// snapshot is named here, before the button, rather than discovered after.
export function RollbackModal({ name, version, detail, onClose, onRollback }: {
  name: string;
  version: AppVersion;
  detail: AppDetailT;
  onClose: () => void;
  onRollback: (ref: string) => void;
}) {
  const isGit = detail.spec.source.type === "git";
  const snap = useSnapshotsBeforeUpdate(detail.spec);
  // An app on auto would take the newer version straight back at its next
  // check, so the rollback turns auto off — said here, before the button,
  // not discovered when the switch is found flipped.
  const auto = detail.spec.updatePolicy === "auto";
  const steps = [
    snap && "snapshot the app's data and databases",
    isGit ? `check out ${version.short} and build it` : `deploy ${version.short}, pinned by digest`,
    detail.spec.deployStrategy === "restart" ? "stop, swap, start" : "start the old version beside the running one",
    detail.spec.health ? `health check ${detail.spec.health.path}` : "wait for the container to stay up",
    detail.spec.deployStrategy === "restart" ? null : "drain and remove the newer replica",
    auto && "turn automatic updates off, so the newer version isn't put back",
    "check for updates again, so the badge shows what you've stepped back from",
  ].filter((s): s is string => !!s);
  return (
    <Modal title={`Roll ${name} back to ${version.short}`} onClose={onClose}>
      <p className="text-sm leading-relaxed text-ink">
        This version last ran {whenShort(version.at)}. Fog puts it back with {name}'s current configuration — it does
        not put the data back. If a newer version has migrated this app's data since, the old version may not read
        it; {snap
          ? "the snapshot fog takes first is the way out of that, from Drive."
          : "and this app has no snapshot before version changes, so there is no way out of that. Turn snapshots on under Drive first if the data matters."}
      </p>
      {auto && (
        <p className="mt-2 text-sm leading-relaxed text-ink">
          {name} updates automatically, which would put the newer version straight back at the next check — so rolling
          back turns automatic updates off. Turn them on again on the Updates tab once the newer version is fixed.
        </p>
      )}
      <div className="mt-3.5 rounded border border-veil-edge bg-code px-3.5 py-3 font-mono text-xs leading-[1.9] text-ink">
        {steps.map((s, i) => <div key={i}>{i + 1} · {s}</div>)}
      </div>
      <div className="mt-[18px] flex justify-end gap-2">
        <Button variant="ghost" onClick={onClose}>Cancel</Button>
        <Button variant="danger" onClick={() => { onClose(); onRollback(version.ref); }}>
          Roll back
        </Button>
      </div>
    </Modal>
  );
}
