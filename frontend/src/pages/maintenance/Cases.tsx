// Cases: the mechanic's work. Each case is one investigation, opened from an
// Inbox item or asked for here, with its conversation, the tools it used,
// and — once it has one — the patch it proposes. The tab is the table of
// cases; a case's id in the URL (?case=12) opens that case in its place, so
// a link from the Inbox lands on it.

import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, Plus } from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { get, post, type CaseDetail, type CaseEntry, type CaseView, type OpenCaseRequest } from "../../api";
import { ErrorLine, LoadError, Loading, Spinner, phaseOf } from "../../components/Async";
import Button from "../../components/Button";
import Markdown from "../../components/Markdown";
import { casesQuery, maintenanceProviderQuery } from "../../queries";
import { useApps } from "../../lib/useApps";
import { GUTTER } from "../../components/Layout";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";
import PlanPanel from "./PlanPanel";
import ConfigPanel from "./ConfigPanel";
import Shipped from "./Shipped";
import { STATUS_WORDS, caseStatusWord } from "./caseStatus";
import { AppMark, AppName, isFog } from "./AppMark";
import Modal from "../../components/Modal";
import { timeAgo } from "../../lib/format";
import { useFlash } from "../../lib/useFlash";
import { useUrlConditions } from "../../lib/useUrlConditions";
import { search } from "../app/Errors";
import { DataTable, type Column } from "@/fog-ui/fog/data-table";
import { useRowSelection } from "@/fog-ui/fog/table-state";
import { BulkBar } from "@/fog-ui/fog/table-toolbar";
import { TableFilterBar, TableFrame, type FilterField } from "@/fog-ui/fog/table-filter-bar";
import { applyConditions } from "@/fog-ui/fog/table-engine";

export default function Cases() {
  const [params, setParams] = useSearchParams();
  const open = Number(params.get("case")) || 0;
  const select = (id: number) => setParams((p) => { if (id) p.set("case", String(id)); else p.delete("case"); return p; });
  if (open) {
    return (
      <div className={`flex min-h-0 max-w-5xl flex-1 flex-col py-6 ${GUTTER}`}>
        <CaseThread key={open} id={open} onBack={() => select(0)} />
      </div>
    );
  }
  return <CaseList onSelect={select} />;
}

const isEnded = (c: CaseView) => c.status === "closed" || c.status === "failed";

const KIND_LABELS: Record<string, string> = { fix: "Fix a problem", change: "Change how it works", port: "Port a patch" };

// A case that wants the operator reads loudest; one that is over, quietest.
const STATUS_TONE: Record<string, string> = {
  waiting: "bg-warn/10 text-warn",
  proposed: "bg-accent/10 text-accent",
  planned: "bg-accent/10 text-accent",
  failed: "bg-warn/10 text-ink-muted ring-1 ring-warn/40",
  closed: "bg-fog-700/50 text-ink-muted",
};

function CaseStatus({ c }: { c: CaseView }) {
  const tone = c.running ? "" : STATUS_TONE[c.status];
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[10px] font-medium ${tone || "bg-fog-700/50 text-ink"}`}>
      {c.running && <Spinner />}
      {caseStatusWord(c)}
    </span>
  );
}

const COLUMNS: Column<CaseView>[] = [
  {
    key: "case",
    header: "Case",
    className: "overflow-hidden",
    sortValue: (c) => c.title.toLowerCase(),
    cell: (c) => (
      <>
        <p className={`truncate font-medium ${isEnded(c) ? "text-ink-muted" : "text-ink"}`}>{c.title}</p>
        <p className="mt-0.5 truncate text-xs text-ink-muted">
          Case {c.id} · {KIND_LABELS[c.kind] ?? c.kind}
        </p>
      </>
    ),
  },
  {
    key: "app",
    header: "App",
    className: "w-44 overflow-hidden",
    hideBelow: "lg",
    sortValue: (c) => c.app ?? null,
    cell: (c) => (c.app ? <AppName app={c.app} className="max-w-full text-ink" /> : <span className="text-ink-faint">—</span>),
  },
  { key: "status", header: "Status", className: "w-36", sortValue: (c) => caseStatusWord(c), cell: (c) => <CaseStatus c={c} /> },
  {
    key: "updated",
    header: "Updated",
    align: "right",
    className: "w-32 whitespace-nowrap",
    cellClassName: "text-xs text-ink-muted",
    firstDirection: "desc",
    sortValue: (c) => c.updatedAt,
    cell: (c) => timeAgo(c.updatedAt),
  },
];

// Open is where the work is, so it's where the list starts; taking the
// filter off shows the closed cases too.
const DEFAULTS = [{ field: "state", operator: "equals" as const, value: "open" }];

// The cases as a table: filtered, searched, and ticked several at a time, so
// a run of cases about the same thing (a database that fell over, and every
// app that noticed) closes in one go.
function CaseList({ onSelect }: { onSelect: (id: number) => void }) {
  const cases = useQuery(casesQuery);
  const provider = useQuery(maintenanceProviderQuery);
  const canAsk = !!provider.data?.ready;
  const [asking, setAsking] = useState(false);
  const [q, setQ] = useState("");
  const [note, flash] = useFlash();
  const all = cases.data;
  const fields = useMemo<FilterField<CaseView>[]>(() => {
    const apps = [...new Set((all ?? []).map((c) => c.app).filter((a): a is string => !!a))].sort();
    return [
      {
        key: "state",
        label: "State",
        kind: "choice",
        options: [{ value: "open", label: "open" }, { value: "closed", label: "closed" }],
        value: (c) => (isEnded(c) ? "closed" : "open"),
        blank: false,
      },
      {
        key: "status",
        label: "Status",
        kind: "choice",
        options: STATUS_WORDS.map((s) => ({ value: s, label: s })),
        value: (c) => caseStatusWord(c),
        blank: false,
      },
      { key: "app", label: "App", kind: "choice", options: apps.map((a) => ({ value: a, label: a })), value: (c) => c.app ?? null, blank: "No app" },
      {
        key: "kind",
        label: "Kind",
        kind: "choice",
        options: Object.entries(KIND_LABELS).map(([value, label]) => ({ value, label })),
        value: (c) => c.kind,
        blank: false,
      },
    ];
  }, [all]);
  const filters = useUrlConditions({ fields: ["state", "status", "app", "kind"], defaults: DEFAULTS });
  const rows = useMemo(
    () => search(applyConditions(all ?? [], fields, filters.conditions, filters.matchAll), q, (c) => [c.title, c.app, `case ${c.id}`, caseStatusWord(c)]),
    [all, fields, filters.conditions, filters.matchAll, q],
  );
  // Only what's on screen can be acted on: a case filtered away, or closed
  // out of this view, leaves the selection with it.
  const shownIds = useMemo(() => rows.map((c) => String(c.id)), [rows]);
  const selection = useRowSelection(shownIds);
  const picked = useMemo(() => rows.filter((c) => selection.selected.includes(String(c.id))), [rows, selection.selected]);
  const phase = phaseOf(cases, all?.length);
  const filtered = filters.conditions.length > 0 || Boolean(q.trim());

  return (
    <div className={`min-h-0 flex-1 space-y-3 overflow-y-auto py-6 ${GUTTER}`}>
      {provider.data && !provider.data.ready && (
        <p className="text-xs text-ink-muted">The mechanic is off until it's connected to think or has an API key (Settings › AI assistants).</p>
      )}
      <TableFrame
        toolbar={
          <TableFilterBar
            fields={fields}
            {...filters}
            search={{ value: q, onChange: setQ, placeholder: "Search cases…" }}
            count={phase === "ready" || phase === "empty" ? rows.length : undefined}
            noun="case"
            actions={
              <>
                {note && <span role="status" className={`text-xs ${note.includes("couldn't") ? "text-warn" : "text-accent"}`}>{note}</span>}
                {canAsk && (
                  <Button size="sm" onClick={() => setAsking(true)}>
                    <Plus aria-hidden /> New case
                  </Button>
                )}
              </>
            }
          />
        }
        bulk={<CaseBulkBar cases={picked} onClear={selection.clear} onResult={flash} />}
      >
        {phase === "error" ? (
          <div className="p-3">
            <LoadError label="Couldn't list the cases." error={cases.error} onRetry={() => cases.refetch()} />
          </div>
        ) : (
          <DataTable
            caption="Cases"
            columns={COLUMNS}
            rows={rows}
            rowKey={(c) => String(c.id)}
            onRowClick={(c) => onSelect(c.id)}
            loading={phase === "loading"}
            selection={{ ...selection, rowLabel: (c) => `Select case ${c.id}: ${c.title}`, allLabel: "Select all cases" }}
            filtered={filtered}
            empty={
              <>
                <p>No cases yet.</p>
                <p className="mt-1 text-sm">Investigate something from the Inbox{canAsk && ", or ask the mechanic with New case"}.</p>
              </>
            }
            noMatch={q.trim() ? `No cases match “${q.trim()}”.` : "No cases match these filters."}
            fixed
            tableClassName="text-cell"
          />
        )}
      </TableFrame>
      {asking && (
        <Modal title="New case" onClose={() => setAsking(false)}>
          <NewCase
            onOpened={(id) => {
              setAsking(false);
              onSelect(id);
            }}
          />
        </Modal>
      )}
    </div>
  );
}

// Closing and reopening are one POST per case, so the bar counts what came
// back: a case the mechanic is still working on won't close, and the ones
// that didn't go through stay ticked for another try.
function CaseBulkBar({ cases, onClear, onResult }: { cases: CaseView[]; onClear: () => void; onResult: (note: string) => void }) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState("");
  const closable = cases.filter((c) => !isEnded(c));
  const reopenable = cases.filter(isEnded);

  async function run(action: "close" | "reopen", targets: CaseView[], done: string) {
    setBusy(action);
    onResult("");
    const results = await Promise.allSettled(targets.map((c) => post(`/api/maintenance/cases/${c.id}/${action}`, {})));
    const failed = results.filter((r) => r.status === "rejected").length;
    await Promise.all([
      qc.invalidateQueries({ queryKey: casesQuery.queryKey }),
      qc.invalidateQueries({ queryKey: ["maintenance-case"] }),
    ]);
    setBusy("");
    if (failed === 0) {
      onResult(`${targets.length} ${done}`);
      onClear();
    } else {
      onResult(`${targets.length - failed} of ${targets.length} ${done}; ${failed} couldn't be${action === "close" ? " (still being worked on)" : ""}`);
    }
  }

  return (
    <BulkBar count={cases.length} noun="case" onClear={onClear} className="border-hair bg-fog-800/40 px-3">
      {closable.length > 0 && (
        <Button size="sm" disabled={!!busy} onClick={() => run("close", closable, "closed")}>
          {busy === "close" ? "Closing…" : closable.length === cases.length ? "Close" : `Close ${closable.length}`}
        </Button>
      )}
      {reopenable.length > 0 && (
        <Button size="sm" disabled={!!busy} onClick={() => run("reopen", reopenable, "reopened")}>
          {busy === "reopen" ? "Reopening…" : reopenable.length === cases.length ? "Reopen" : `Reopen ${reopenable.length}`}
        </Button>
      )}
    </BulkBar>
  );
}

function NewCase({ onOpened }: { onOpened: (id: number) => void }) {
  const qc = useQueryClient();
  const apps = useApps();
  const [app, setApp] = useState("");
  const [kind, setKind] = useState<"fix" | "change">("fix");
  const [prompt, setPrompt] = useState("");
  const err = useErrorLine();
  const create = useMutation({
    mutationFn: (body: OpenCaseRequest) => post<CaseView>("/api/maintenance/cases", body),
    onMutate: err.clear,
    onSuccess: (c) => {
      setPrompt("");
      qc.invalidateQueries({ queryKey: casesQuery.queryKey });
      onOpened(c.id);
    },
    onError: err.fail("Couldn't open the case"),
  });
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        create.mutate({ app: app || undefined, kind, prompt });
      }}
    >
      <textarea
        className="block h-28 w-full rounded-md border border-hair bg-transparent p-2 text-sm text-ink"
        placeholder="Ask the mechanic… (“why does Fin's import fail?”, “make Fin tag transfers”)"
        autoFocus
        value={prompt}
        onChange={(e) => setPrompt(e.target.value)}
      />
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <select className="rounded-md border border-hair bg-transparent px-1 py-1 text-ink" value={app} onChange={(e) => setApp(e.target.value)} aria-label="App">
          <option value="">No app</option>
          <option value="fog">fog (this server)</option>
          {apps.data?.map((a) => <option key={a.name} value={a.name}>{a.name}</option>)}
        </select>
        <select className="rounded-md border border-hair bg-transparent px-1 py-1 text-ink" value={kind} onChange={(e) => setKind(e.target.value as "fix" | "change")} aria-label="Kind">
          <option value="fix">Fix a problem</option>
          <option value="change">Change how it works</option>
        </select>
        <Button type="submit" size="sm" variant="primary" disabled={create.isPending || !prompt.trim()}>
          {create.isPending ? "Opening…" : "Ask"}
        </Button>
      </div>
      <ErrorLine error={err.error} />
    </form>
  );
}

function CaseThread({ id, onBack }: { id: number; onBack: () => void }) {
  const qc = useQueryClient();
  const key = ["maintenance-case", id];
  const q = useQuery({
    queryKey: key,
    queryFn: () => get<CaseDetail>(`/api/maintenance/cases/${id}`),
    refetchInterval: (query) => (query.state.data?.case.running || query.state.data?.case.status === "applying" || query.state.data?.case.status === "watching" ? 2000 : 15000),
  });
  const [text, setText] = useState("");
  const err = useErrorLine();
  const onCase = (d: CaseDetail) => {
    qc.setQueryData(key, d);
    qc.invalidateQueries({ queryKey: casesQuery.queryKey });
  };
  const say = useMutation({
    mutationFn: () => post<CaseDetail>(`/api/maintenance/cases/${id}/messages`, { text }),
    onMutate: err.clear,
    onSuccess: (d) => {
      setText("");
      onCase(d);
    },
    onError: err.fail("Couldn't send that"),
  });
  const close = useMutation({
    mutationFn: () => post<CaseDetail>(`/api/maintenance/cases/${id}/close`, {}),
    onMutate: err.clear,
    onSuccess: onCase,
    onError: err.fail("Couldn't close the case"),
  });
  const reopen = useMutation({
    mutationFn: () => post<CaseDetail>(`/api/maintenance/cases/${id}/reopen`, {}),
    onMutate: err.clear,
    onSuccess: (d) => { onCase(d); },
    onError: err.fail("Couldn't reopen the case"),
  });
  const scroller = useRef<HTMLDivElement>(null);
  // Anything new in the conversation — an entry, the mechanic starting or
  // stopping, a proposal — brings the bottom into view. The 2s poll hands
  // back a fresh object each time, so this keys on what changed, not on it.
  const d = q.data;
  const shape = d ? `${d.transcript.length}|${d.case.running}|${d.case.status}|${!!d.proposal}|${!!d.plan}|${d.case.error ?? ""}` : "";
  useLayoutEffect(() => {
    const el = scroller.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [shape]);
  const back = (
    <button onClick={onBack} className="flex shrink-0 items-center gap-1 self-start text-sm text-ink-muted hover:text-ink">
      <ArrowLeft className="size-3.5" aria-hidden /> All cases
    </button>
  );
  if (q.isError) return <div className="space-y-4">{back}<LoadError label="Couldn't open that case." error={q.error} onRetry={() => q.refetch()} /></div>;
  if (!q.data) return <div className="space-y-4">{back}<Loading label="Opening the case…" /></div>;
  const c = q.data.case;
  const ended = isEnded(c);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      {back}
      <div className="flex shrink-0 flex-wrap items-start gap-3">
        {c.app && <AppMark app={c.app} size={36} />}
        <div className="min-w-0 flex-1">
          <h3 className="text-base font-semibold text-ink">{c.title}</h3>
          <p className="text-xs text-ink-muted">
            Case {c.id} · {c.kind}
            {c.app && <> · {c.app}</>} · {caseStatusWord(c)} · {Math.round(c.tokens / 1000)}k tokens
          </p>
        </div>
        {!ended && (
          <Button size="sm" disabled={c.running || close.isPending} onClick={() => close.mutate()}>
            Close case
          </Button>
        )}
      </div>
      <div ref={scroller} className="min-h-0 flex-1 space-y-4 overflow-y-auto pr-1">
        {c.error && <p className="rounded-md border border-warn/30 bg-warn/10 p-2 text-xs text-warn">{c.error}</p>}
        <div className="space-y-2">
          {groupEntries(q.data.transcript).map((g, i) =>
            Array.isArray(g) ? <ToolRun key={i} entries={g} /> : <EntryRow key={i} e={g} opening={i === 0 ? c : undefined} />,
          )}
          {c.running && (
            <p className="flex items-center gap-2 text-xs text-ink-muted"><Spinner /> The mechanic is working…</p>
          )}
        </div>
        {q.data.proposal && <PlanPanel detail={q.data} onCase={onCase} />}
        {q.data.configProposal && <ConfigPanel detail={q.data} onCase={onCase} />}
        <Shipped detail={q.data} />
      </div>
      {!ended && (
        <form
          className="shrink-0 space-y-2"
          onSubmit={(e) => {
            e.preventDefault();
            say.mutate();
          }}
        >
          <textarea
            className="block h-20 w-full rounded-md border border-hair bg-transparent p-2 text-sm text-ink"
            placeholder={c.running ? "The mechanic is working…" : "Reply to the mechanic"}
            value={text}
            disabled={c.running}
            onChange={(e) => setText(e.target.value)}
          />
          <Button type="submit" size="sm" variant="primary" disabled={c.running || say.isPending || !text.trim()}>Send</Button>
        </form>
      )}
      {ended && (
        <div className="flex shrink-0 items-center gap-3 border-t border-hair pt-3 text-xs text-ink-muted">
          <p className="flex-1">
            This case {c.status === "failed" ? "failed" : "was closed"}
            {c.closedAt && <> on {new Date(c.closedAt).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}</>}.
          </p>
          <button onClick={() => reopen.mutate()} disabled={reopen.isPending} className="font-medium text-accent hover:underline disabled:opacity-50">
            {reopen.isPending ? "Reopening…" : "Reopen Case"}
          </button>
        </div>
      )}
      <ErrorLine error={err.error} className="shrink-0 text-sm text-warn" />
    </div>
  );
}

const isToolEntry = (e: CaseEntry) => e.role === "tool" || (e.role === "mechanic" && !!e.tool);

// A run of tool calls and their results, back to back, reads as one line:
// the latest call and how many there have been. The run opens to the full
// list for anyone who wants every call.
function groupEntries(entries: CaseEntry[]): (CaseEntry | CaseEntry[])[] {
  const out: (CaseEntry | CaseEntry[])[] = [];
  for (const e of entries) {
    const last = out[out.length - 1];
    if (isToolEntry(e) && Array.isArray(last)) last.push(e);
    else out.push(isToolEntry(e) ? [e] : e);
  }
  return out;
}

function ToolRun({ entries }: { entries: CaseEntry[] }) {
  const [open, setOpen] = useState(false);
  const calls = entries.filter((e) => e.role === "mechanic");
  const latest = calls[calls.length - 1] ?? entries[entries.length - 1];
  const failed = entries.filter((e) => e.role === "tool" && e.isError).length;
  if (open) {
    return (
      <div className="space-y-1 border-l border-hair pl-2">
        <button onClick={() => setOpen(false)} className="text-xs text-ink-muted hover:text-ink">
          Hide {calls.length} tool {calls.length === 1 ? "call" : "calls"}
        </button>
        {entries.map((e, i) => <EntryRow key={i} e={e} />)}
      </div>
    );
  }
  return (
    <button onClick={() => setOpen(true)} className="flex items-center gap-2 text-xs text-ink-muted hover:text-ink">
      <span className="font-mono">→ {latest.tool ?? "tool"}</span>
      <span>
        · {calls.length} tool {calls.length === 1 ? "call" : "calls"}
        {failed > 0 && <span className="text-warn"> · {failed} failed</span>}
      </span>
    </button>
  );
}

// CaseFacts heads the case's opening message: what kind of case it is and
// which app it is about.
function CaseFacts({ c }: { c: CaseView }) {
  return (
    <dl className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-xs">
      <div className="flex gap-1.5">
        <dt className="text-ink-muted">Kind</dt>
        <dd className="font-medium text-ink">{KIND_LABELS[c.kind] ?? c.kind}</dd>
      </div>
      {c.app && (
        <div className="flex gap-1.5">
          <dt className="text-ink-muted">App</dt>
          <dd className="font-medium">
            {isFog(c.app) ? <span className="text-ink">fog</span> : <Link to={paths.app(c.app)} className="text-accent hover:underline">{c.app}</Link>}
          </dd>
        </div>
      )}
    </dl>
  );
}

function EntryRow({ e, opening }: { e: CaseEntry; opening?: CaseView }) {
  const [open, setOpen] = useState(false);
  if (e.role === "operator") {
    return (
      <div className="rounded-md bg-hover p-3 text-sm text-ink">
        {opening && <CaseFacts c={opening} />}
        <p className="mb-1 text-xs text-ink-muted">{e.author}</p>
        <p className="whitespace-pre-wrap">{e.text}</p>
      </div>
    );
  }
  if (e.role === "mechanic" && !e.tool) {
    return (
      <div className="p-1 text-sm text-ink">
        <Markdown>{e.text ?? ""}</Markdown>
      </div>
    );
  }
  const label = e.role === "mechanic" ? `→ ${e.tool}` : `← ${e.tool ?? "result"}${e.isError ? " (failed)" : ""}`;
  const body = e.role === "mechanic" ? e.input : e.text;
  return (
    <div className="text-xs">
      <button onClick={() => setOpen(!open)} className={`font-mono ${e.isError ? "text-warn" : "text-ink-muted"} hover:text-ink`}>
        {label}
      </button>
      {open && body && <pre className="mt-1 max-h-72 overflow-auto rounded-md bg-fog-950 p-2 font-mono text-[11px] text-ink">{body}</pre>}
    </div>
  );
}
