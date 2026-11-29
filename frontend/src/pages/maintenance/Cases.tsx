// Cases: the mechanic's work. Each case is one investigation, opened from an
// Inbox item or asked for here, with its conversation, the tools it used,
// and — once it has one — the patch it proposes. The case's id rides the
// URL (?case=12), so a link from the Inbox opens it.

import { useLayoutEffect, useRef, useState } from "react";
import { ChevronRight, Plus } from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { get, post, type CaseDetail, type CaseEntry, type CaseView, type OpenCaseRequest } from "../../api";
import { ErrorLine, LoadError, Loading, Spinner } from "../../components/Async";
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
import { caseStatusWord } from "./caseStatus";

export default function Cases() {
  const [params, setParams] = useSearchParams();
  const open = Number(params.get("case")) || 0;
  const select = (id: number) => setParams((p) => { if (id) p.set("case", String(id)); else p.delete("case"); return p; });
  const q = useQuery(casesQuery);
  const provider = useQuery(maintenanceProviderQuery);
  const [asking, setAsking] = useState(false);
  const canAsk = !!provider.data?.ready;
  const openCases = q.data?.filter((c) => !isEnded(c)) ?? [];
  const closedCases = q.data?.filter(isEnded) ?? [];
  // The closed cases fold away, but open themselves when the case on
  // screen is one of them (a link from the Inbox to a closed case).
  const [showClosed, setShowClosed] = useState<boolean | null>(null);
  const showingClosed = showClosed ?? closedCases.some((c) => c.id === open);
  return (
    <div className={`grid min-h-0 flex-1 gap-6 py-6 lg:grid-cols-[18rem_1fr] ${GUTTER}`}>
      <div className="flex min-h-0 flex-col gap-3">
        <div className="flex items-center justify-between">
          <h2 className="text-base font-semibold text-ink">Cases</h2>
          {canAsk && (
            <Button
              size="sm"
              variant="ghost"
              aria-label={asking ? "Hide the new case form" : "New case"}
              aria-expanded={asking}
              title="New case"
              onClick={() => setAsking(!asking)}
            >
              <Plus className={`transition-transform ${asking ? "rotate-45" : ""}`} aria-hidden />
            </Button>
          )}
        </div>
        {provider.data && !provider.data.ready && (
          <p className="text-xs text-ink-muted">The mechanic is off until it's connected to think or has an API key (Settings › AI assistants).</p>
        )}
        {canAsk && asking && (
          <NewCase
            onOpened={(id) => {
              setAsking(false);
              select(id);
            }}
          />
        )}
        {q.isError && <LoadError label="Couldn't list the cases." error={q.error} onRetry={() => q.refetch()} />}
        {!q.data && !q.isError && <Loading label="Loading cases…" />}
        {q.data && q.data.length === 0 && (
          <p className="text-xs text-ink-muted">No cases yet. Investigate something from the Inbox{canAsk && ", or ask with +"}.</p>
        )}
        <div className="min-h-0 flex-1 overflow-y-auto">
          <ul className="space-y-1">
            {openCases.map((c) => <CaseItem key={c.id} c={c} selected={open === c.id} onSelect={select} />)}
          </ul>
          {closedCases.length > 0 && (
            <div className="mt-3 border-t border-hair pt-2">
              <button
                onClick={() => setShowClosed(!showClosed)}
                aria-expanded={showingClosed}
                className="flex w-full items-center gap-1 px-1 py-1 text-xs font-medium text-ink-muted hover:text-ink"
              >
                <ChevronRight className={`size-3.5 transition-transform ${showingClosed ? "rotate-90" : ""}`} aria-hidden />
                Closed <span className="font-normal">({closedCases.length})</span>
              </button>
              {showingClosed && (
                <ul className="mt-1 space-y-1">
                  {closedCases.map((c) => <CaseItem key={c.id} c={c} selected={open === c.id} onSelect={select} />)}
                </ul>
              )}
            </div>
          )}
        </div>
      </div>
      <div className="flex min-h-0 min-w-0 flex-col">
        {open ? <CaseThread key={open} id={open} /> : <p className="text-sm text-ink-muted">Pick a case to see the mechanic's work.</p>}
      </div>
    </div>
  );
}

const isEnded = (c: CaseView) => c.status === "closed" || c.status === "failed";

function CaseItem({ c, selected, onSelect }: { c: CaseView; selected: boolean; onSelect: (id: number) => void }) {
  return (
    <li>
      <button
        onClick={() => onSelect(c.id)}
        className={`w-full rounded-md px-2.5 py-2 text-left text-sm ${selected ? "bg-accent/10 text-accent" : isEnded(c) ? "text-ink-muted hover:bg-hover hover:text-ink" : "text-ink hover:bg-hover"}`}
      >
        <span className="line-clamp-2">{c.title}</span>
        <span className="mt-0.5 flex items-center gap-1.5 text-xs text-ink-muted">
          {c.running && <Spinner />}
          {c.app && <span>{c.app} ·</span>}
          {caseStatusWord(c)}
        </span>
      </button>
    </li>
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
      className="space-y-2 rounded-lg border border-hair p-3"
      onSubmit={(e) => {
        e.preventDefault();
        create.mutate({ app: app || undefined, kind, prompt });
      }}
    >
      <textarea
        className="block h-20 w-full rounded-md border border-hair bg-transparent p-2 text-sm text-ink"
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

function CaseThread({ id }: { id: number }) {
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
  if (q.isError) return <LoadError label="Couldn't open that case." error={q.error} onRetry={() => q.refetch()} />;
  if (!q.data) return <Loading label="Opening the case…" />;
  const c = q.data.case;
  const ended = isEnded(c);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <div className="flex shrink-0 flex-wrap items-start gap-3">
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

const KIND_LABELS: Record<string, string> = { fix: "Fix a problem", change: "Change how it works", port: "Port a patch" };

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
            {c.app === "fog" ? <span className="text-ink">fog</span> : <Link to={paths.app(c.app)} className="text-accent hover:underline">{c.app}</Link>}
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
