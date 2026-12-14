// Configuration issues (the Inbox's Issues and Resolved tabs). Fog
// re-derives what should be true against what is true every sweep; the
// discrepancies land here. Open notices lead the Issues list — steps only
// a person can take, which stay until dismissed (see Notices.tsx). Issues holds what is still open; Resolved holds
// what a human acknowledged and what stopped reproducing on its own — one
// archive rather than the two sub-tabs this used to carry, which split a
// short list into two shorter ones for no gain.

import InvestigateButton from "../../components/InvestigateButton";
import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { get, post, type Issue, type IssuesSummary } from "../../api";
import { ErrorLine, LoadError, Loading, StaleNote, errorText, phaseOf } from "../../components/Async";
import Button from "../../components/Button";
import Markdown from "../../components/Markdown";
import { plainLine } from "../../lib/plainLine";
import { timeAgo } from "../../lib/format";
import { inboxSummaryKey, useMarkViewed } from "../../lib/useInbox";
import { issuesKey, issuesQuery, noticesKey } from "../../queries";
import { NoticeBadge, NoticeDetail, noticeSel, useDismissNotice, useNotices } from "./Notices";
import { DetailPane, EmptyList, InboxRow, InboxSplit, NoSelection, Tag } from "./Split";
import { displayName } from "../../lib/displayName";
import { useErrorLine } from "../../lib/useErrorLine";

const CATEGORY_LABELS: Record<string, string> = {
  database: "Database",
  backups: "Backups",
  network: "Network",
  storage: "Storage",
  runtime: "Runtime",
  host: "Fog host",
  app: "Reported by an app",
  docs: "A manual",
};

const SEVERITY_RANK: Record<string, number> = { critical: 0, warning: 1, info: 2 };

function SeverityBadge({ issue }: { issue: Issue }) {
  if (issue.status === "resolved") {
    return (
      <span className="rounded-full bg-accent/10 px-2 py-px text-[11px] font-medium text-accent">
        Resolved
      </span>
    );
  }
  if (issue.status === "acked") {
    return (
      <span className="rounded-full border border-hair px-2 py-px text-[11px] font-medium text-ink-muted">
        Acknowledged
      </span>
    );
  }
  const tones: Record<string, string> = {
    critical: "border-warn/40 bg-warn/10 text-warn",
    warning: "border-transparent bg-warn/10 text-warn",
    info: "border-hair text-ink-muted",
  };
  return (
    <span className={`rounded-full border px-2 py-px text-[11px] font-medium capitalize ${tones[issue.severity]}`}>
      {issue.severity}
    </span>
  );
}

export default function Issues({ archive }: { archive?: boolean }) {
  const qc = useQueryClient();
  const [params, setParams] = useSearchParams();
  const actionErr = useErrorLine();

  // "open" and "done" are the two halves of the whole set: the tab you are
  // on decides which, and there is no third state to filter to.
  const status = archive ? "done" : "open";
  const q = useQuery({ ...issuesQuery(status), refetchInterval: 15000 });

  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: issuesKey }),
      qc.invalidateQueries({ queryKey: noticesKey }),
      qc.invalidateQueries({ queryKey: inboxSummaryKey }),
    ]);

  const act = useMutation({
    mutationFn: ({ id, action }: { id: number; action: "ack" | "unack" }) =>
      post(`/api/issues/${id}/${action}`),
    onMutate: actionErr.clear,
    onSuccess: () => refresh(),
    onError: actionErr.fail("Action failed"),
  });
  // Fixes fog can apply itself: mount what an app cannot see of the apps it
  // uses, or restart one holding a dead handle on a folder.
  const fix = useMutation({
    mutationFn: ({ kind, app }: { kind: string; app: string }) =>
      kind === "app-unwired"
        ? post(`/api/apps/${encodeURIComponent(app)}/wire`)
        : post(`/api/apps/${encodeURIComponent(app)}/actions`, { action: "restart" }),
    onMutate: actionErr.clear,
    onSuccess: () => refresh(),
    onError: actionErr.fail("Fix failed"),
  });

  // "Scanning…" holds until the sweep's own timestamp advances past where it
  // stood when the button was pressed — the POST returning only means the
  // sweep started, and refreshing on a timer risks presenting pre-scan data
  // as the scan's result.
  const [scanning, setScanning] = useState(false);
  const gone = useRef(false);
  useEffect(() => {
    gone.current = false;
    return () => { gone.current = true; };
  }, []);

  const scan = useMutation({
    mutationFn: async () => {
      const baseline = q.data?.lastScanAt ?? "";
      await post("/api/issues/scan");
      return baseline;
    },
    onMutate: actionErr.clear,
    onSuccess: (baseline) => {
      setScanning(true);
      void watchScan(baseline);
    },
    onError: actionErr.fail("Scan failed"),
  });

  async function watchScan(baseline: string) {
    const deadline = Date.now() + 60_000;
    for (;;) {
      await new Promise((r) => setTimeout(r, 1500));
      if (gone.current) return;
      try {
        const s = await get<IssuesSummary>("/api/issues/summary");
        if (gone.current) return;
        if (s.lastScanAt && s.lastScanAt !== baseline) break;
      } catch {
        // A dropped poll isn't an answer; keep asking until the deadline.
      }
      if (Date.now() > deadline) {
        actionErr.set("The scan hasn't reported finishing after a minute — it may still be running. The list shows the last recorded sweep.");
        break;
      }
    }
    await refresh();
    if (!gone.current) setScanning(false);
  }

  const issues = [...(q.data?.issues ?? [])].sort(
    (a, b) => SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity] || b.lastSeen.localeCompare(a.lastSeen),
  );
  // Notices only on the open list: a dismissed notice is gone, not archived.
  const noticesQ = useNotices(!archive);
  const notices = archive ? [] : noticesQ.data?.notices ?? [];
  const issuesPhase = phaseOf(q, q.data?.issues.length);
  // Empty means empty of both; a notice alone is a list worth showing.
  const phase = issuesPhase === "empty" && notices.length > 0 ? "ready" : issuesPhase;

  const sel = params.get("sel");
  const selectedId = sel && /^\d+$/.test(sel) ? Number(sel) : null;
  // Acknowledging moves an issue to the other tab, and dismissing removes a
  // notice, so an id can outlive its presence in this list — the pane
  // empties rather than showing a ghost.
  const current = issues.find((i) => i.id === selectedId) ?? null;
  const currentNotice = notices.find((n) => noticeSel(n.id) === sel) ?? null;
  useMarkViewed("issues", current?.id ?? null);
  useMarkViewed("notices", currentNotice?.id ?? null);
  const select = (id: string | number | null) => {
    const next = new URLSearchParams(params);
    if (id === null) next.delete("sel");
    else next.set("sel", String(id));
    setParams(next, { replace: true });
  };
  const dismiss = useDismissNotice(
    () => select(null),
    actionErr.fail("Couldn't dismiss the notice"),
  );

  return (
    <InboxSplit
      selected={!!current || !!currentNotice}
      list={
        <>
          {!archive && (
            <div className="flex items-center justify-between gap-3 border-b border-divider px-4 py-2">
              <span className="text-xs text-ink-muted">
                {q.data ? (q.data.lastScanAt ? `Scanned ${timeAgo(q.data.lastScanAt)}` : "No scan yet") : ""}
              </span>
              <Button size="sm" onClick={() => scan.mutate()} disabled={scan.isPending || scanning}>
                {scan.isPending || scanning ? "Scanning…" : "Scan now"}
              </Button>
            </div>
          )}
          <ErrorLine error={actionErr.error} className="px-4 py-2 text-sm text-warn" />
          {!archive && noticesQ.isError && (
            <p className="px-4 py-2 text-sm text-warn">{errorText(noticesQ.error, "Couldn't load notices")} — issues below are still current.</p>
          )}

          {phase === "loading" ? (
            <div className="p-4">
              <Loading label="Loading issues…" />
            </div>
          ) : phase === "error" ? (
            <div className="p-4">
              <LoadError label="Couldn't load issues." error={q.error} onRetry={() => q.refetch()} />
            </div>
          ) : phase === "empty" ? (
            <EmptyList
              title={archive ? "Nothing here yet." : "No configuration issues. 🎉"}
              hint={
                archive
                  ? "Issues you acknowledge, and issues that stop reproducing, are kept here as history."
                  : "Fog scans hourly; anything it finds lands here before it becomes a failure, along with any step only you can take."
              }
            />
          ) : (
            <>
            {notices.map((n) => (
              <InboxRow
                key={noticeSel(n.id)}
                selected={noticeSel(n.id) === sel}
                onClick={() => select(noticeSel(n.id))}
                badge={<NoticeBadge />}
                title={displayName(n.title)}
                when={timeAgo(n.createdAt)}
                tag={n.app ? <Tag>{n.app}</Tag> : undefined}
                subtitle={n.body ? displayName(plainLine(n.body)) : undefined}
              />
            ))}
            {issues.map((i) => (
              <InboxRow
                key={i.id}
                selected={i.id === selectedId}
                onClick={() => select(i.id)}
                badge={<SeverityBadge issue={i} />}
                title={i.title}
                when={timeAgo(i.lastSeen)}
                tag={i.appName ? <Tag>{i.appName}</Tag> : undefined}
                subtitle={CATEGORY_LABELS[i.category || "host"] ?? i.category}
              />
            ))}
            </>
          )}
          {q.isError && q.data && (
            <div className="p-4">
              <StaleNote what="this list" />
            </div>
          )}
        </>
      }
      detail={
        currentNotice ? (
          <NoticeDetail notice={currentNotice} dismiss={dismiss} onBack={() => select(null)} />
        ) : current ? (
          <DetailPane onBack={() => select(null)}>
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <SeverityBadge issue={current} />
                  <span className="text-hint text-ink-muted">
                    {CATEGORY_LABELS[current.category || "host"] ?? current.category}
                  </span>
                  {current.appName && <Tag>{current.appName}</Tag>}
                </div>
                <h2 className="mt-2 break-words text-lg font-semibold text-ink">{current.title}</h2>
              </div>
              {current.status !== "resolved" && (
                <InvestigateButton source={`issue:${current.id}`} app={current.appName || undefined} />
              )}
              {current.status === "open" && (
                <Button size="sm" onClick={() => act.mutate({ id: current.id, action: "ack" })} disabled={act.isPending}>
                  Acknowledge
                </Button>
              )}
              {current.status === "acked" && (
                <Button size="sm" onClick={() => act.mutate({ id: current.id, action: "unack" })} disabled={act.isPending}>
                  Reopen
                </Button>
              )}
            </div>

            {current.kind === "app-reported" && (
              <p className="mt-3 text-hint text-ink-muted">
                {current.appName ?? "The app"} reported this itself; the words are its own.
                {!current.fix && current.fixUrl?.startsWith("https://") && (
                  <>
                    {" "}
                    <a href={current.fixUrl} target="_blank" rel="noreferrer" className="font-medium text-accent underline underline-offset-2">
                      Open it in {current.appName ?? "the app"} →
                    </a>
                  </>
                )}
              </p>
            )}

            {current.explained && (
              <p className="mt-3 text-hint text-ink-muted">
                <span className="font-mono text-xs">{current.explained.code}</span>: {current.explained.title}.{" "}
                <Link to={current.explained.url} className="font-medium text-accent underline underline-offset-2">
                  What this means
                </Link>
              </p>
            )}

            {current.kind === "docs-report" && (
              <p className="mt-3 text-hint text-ink-muted">
                Someone said a page of {current.appName ? `${current.appName}'s` : "fog's"} manual is wrong; the words are theirs.
              </p>
            )}

            {current.detail && (
              <div className="mt-4">
                <Markdown breaks className="text-ink-muted">{current.detail}</Markdown>
              </div>
            )}

            {current.fix && (
              <div className="mt-4 rounded-md border border-accent/30 bg-accent/10 px-3 py-2">
                <p className="subhead text-accent">Fix</p>
                <div className="mt-1">
                  <Markdown breaks className="text-accent">{current.fix}</Markdown>
                </div>
                {current.appName && (current.kind === "app-unwired" || current.kind === "app-mount-stale") && current.status !== "resolved" && (
                  <Button
                    size="sm"
                    className="mt-2"
                    onClick={() => fix.mutate({ kind: current.kind, app: current.appName! })}
                    disabled={fix.isPending}
                  >
                    {current.kind === "app-unwired" ? "Mount them" : `Restart ${current.appName}`}
                  </Button>
                )}
                {current.fixUrl &&
                  (current.fixUrl.startsWith("https://") ? (
                    // An app's own issue links to the app (docs/issues-contract.md).
                    <a
                      href={current.fixUrl}
                      target="_blank"
                      rel="noreferrer"
                      className="mt-1.5 inline-block text-sm font-medium text-accent underline underline-offset-2 hover:text-accent"
                    >
                      Open it in {current.appName ?? "the app"} →
                    </a>
                  ) : (
                    <Link
                      to={current.fixUrl}
                      className="mt-1.5 inline-block text-sm font-medium text-accent underline underline-offset-2 hover:text-accent"
                    >
                      Go to the fix →
                    </Link>
                  ))}
              </div>
            )}

            <dl className="mt-5 space-y-1 border-t border-hair pt-4 text-xs text-ink-muted">
              <Fact label="First seen" value={timeAgo(current.firstSeen)} />
              <Fact label="Last seen" value={timeAgo(current.lastSeen)} />
              {current.ackedAt && <Fact label="Acknowledged" value={timeAgo(current.ackedAt)} />}
              {current.resolvedAt && <Fact label="Resolved" value={timeAgo(current.resolvedAt)} />}
              <Fact label="Check" value={current.kind} />
            </dl>
          </DetailPane>
        ) : (
          <NoSelection label={archive ? "Pick something to see its history." : "Pick an issue to see what fog found."} />
        )
      }
    />
  );
}

function Fact({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex gap-2">
      <dt className="w-28 shrink-0">{label}</dt>
      <dd className="min-w-0 break-words text-ink-muted">{value}</dd>
    </div>
  );
}
