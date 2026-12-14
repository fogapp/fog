// Settings › Network › DNS: the DNS server fog runs for the house. Every
// device asks it; it answers the household's own names itself, blocks what
// the chosen lists name, and forwards the rest. It is what keeps app names
// working while the Internet is down.

import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { get, post, put } from "../../api";
import type { DnsAdGuardImport, DnsConfig, DnsImport, DnsLookup, DnsLookupResult, DnsQueries, DnsQuery, DnsView } from "../../api";
import { ErrorLine, errorText, LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import Field, { TextArea } from "../../components/Field";
import { Section, StatusLine } from "../../components/Section";
import Toggle from "../../components/Toggle";
import { dnsQuery } from "../../queries";
import { SettingsPage } from "./Frame";
import { Hint } from "@/fog-ui/fog/hint";
import { DataTable } from "@/fog-ui/fog/data-table";
import { applyConditions, type Condition } from "@/fog-ui/fog/table-engine";
import { TableFilterBar, TableFrame, type FilterField } from "@/fog-ui/fog/table-filter-bar";
import { useUrlConditions } from "../../lib/useUrlConditions";
import { useErrorLine } from "../../lib/useErrorLine";
import { formatDateTime } from "../../lib/format";

const RESULT_LABELS: Record<string, string> = {
  fog: "Your domain",
  rewrite: "Rewrite",
  blocked: "Blocked",
  cached: "Cached",
  forwarded: "Forwarded",
  stale: "Kept from before",
  local: "Home-only",
  failed: "Failed",
};

export default function Dns() {
  const qc = useQueryClient();
  const view = useQuery({ ...dnsQuery, refetchInterval: 15_000 });
  // Only the edits are local: the form reads the saved config straight
  // through until something is typed, and again after each save.
  const [edits, setEdits] = useState<DnsConfig | null>(null);
  const dirty = edits !== null;
  const err = useErrorLine();

  const save = useMutation({
    mutationFn: (cfg: DnsConfig) => put<DnsView>("/api/dns", cfg),
    onMutate: err.clear,
    onSuccess: (data) => {
      setEdits(null);
      qc.setQueryData(dnsQuery.queryKey, data);
    },
    onError: err.fail("The DNS settings couldn't be saved."),
  });
  const refresh = useMutation({
    mutationFn: () => post<DnsView>("/api/dns/refresh"),
    onMutate: err.clear,
    onSuccess: (data) => qc.setQueryData(dnsQuery.queryKey, data),
    onError: err.fail("The lists couldn't be refreshed."),
  });

  if (view.isError && !view.data) {
    return (
      <SettingsPage>
        <LoadError label="Couldn't read the DNS settings." error={view.error} onRetry={() => view.refetch()} />
      </SettingsPage>
    );
  }
  if (!view.data) {
    return (
      <SettingsPage>
        <Loading label="reading the DNS settings…" />
      </SettingsPage>
    );
  }

  const st = view.data.status;
  const draft = edits ?? view.data.config;
  const edit = (patch: Partial<DnsConfig>) => setEdits({ ...draft, ...patch });
  // Switches act at once; typed fields wait for Save.
  const saveNow = (patch: Partial<DnsConfig>) => save.mutate({ ...draft, ...patch });

  const tone = st.error ? "warn" : st.listening ? "ok" : "idle";
  const statusText = st.error
    ? st.error
    : st.listening
      ? `Answering on ${st.listening}${st.paused ? " — blocking is paused" : ""}`
      : "Off — nothing on the network is asking fog yet.";

  return (
    <SettingsPage
      status={<StatusLine tone={tone}>{statusText}</StatusLine>}
      description={
        <>
          Fog can be the DNS server for the house. It answers your domain's names itself, so apps and passkeys keep
          working when the Internet is down; it blocks what your chosen lists name; and it forwards everything else to
          a resolver you pick.
        </>
      }
      actions={
        <>
          {dirty && (
            <Button onClick={() => { setEdits(null); err.clear(); }} disabled={save.isPending}>
              Discard
            </Button>
          )}
          <Button variant="primary" onClick={() => save.mutate(draft)} disabled={!dirty || save.isPending}>
            {save.isPending ? "Saving…" : "Save changes"}
          </Button>
        </>
      }
    >
      <div className="space-y-10">
        <ErrorLine error={err.error} />

        <Section id="server" title="The server">
          <Toggle checked={draft.enabled} onChange={(on) => saveNow({ enabled: on })} disabled={save.isPending}
            label="Answer DNS for the house" />
          {st.listening ? (
            <p className="max-w-2xl text-sm text-ink-muted">
              To use it, set your router's DHCP to hand out <code className="font-mono text-ink">{st.listening}</code> as
              the DNS server. Devices switch as their leases renew; one with a DNS server set by hand has to be changed
              by hand. Try a few names below first.
            </p>
          ) : draft.enabled ? (
            <p className="max-w-2xl text-sm text-ink-muted">
              It is switched on but not answering yet, for the reason above. Everything below can still be set up and
              tried.
            </p>
          ) : (
            <p className="max-w-2xl text-sm text-ink-muted">
              While it is off, nothing listens on port 53, and everything below can still be set up and tried.
            </p>
          )}
          {st.domain && st.address && (
            <p className="max-w-2xl text-sm text-ink-muted">
              <code className="font-mono text-ink">{st.domain}</code> and every name under it are answered{" "}
              <code className="font-mono text-ink">{st.address}</code> automatically. There is nothing to add for your
              apps.
            </p>
          )}
        </Section>

        <LookupSection listening={st.listening} />

        <Section id="rewrites" title="Rewrites"
          description="Names answered here, ahead of everything but your own domain. Start a name with *. to cover everything under it.">
          <div className="max-w-2xl space-y-2">
            {draft.rewrites.map((r, i) => (
              <div key={i} className="flex items-end gap-2">
                <div className="min-w-0 flex-1">
                  <Field label="Name" placeholder="nas.lan" value={r.name}
                    onChange={(e) => edit({ rewrites: draft.rewrites.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)) })} />
                </div>
                <div className="w-44">
                  <Field label="Answer" placeholder="192.168.1.20" value={r.answer}
                    onChange={(e) => edit({ rewrites: draft.rewrites.map((x, j) => (j === i ? { ...x, answer: e.target.value } : x)) })} />
                </div>
                <Hint text="Remove">
                  <Button variant="ghost" aria-label={`Remove the rewrite for ${r.name || "this name"}`}
                    onClick={() => edit({ rewrites: draft.rewrites.filter((_, j) => j !== i) })}>
                    <Trash2 className="size-4" aria-hidden />
                  </Button>
                </Hint>
              </div>
            ))}
            <Button onClick={() => edit({ rewrites: [...draft.rewrites, { name: "", answer: "" }] })}>Add a rewrite</Button>
          </div>
        </Section>

        <Section id="blocking" title="Blocking"
          description="Names on these lists are answered 0.0.0.0, on every device, with nothing installed on them. Lists are fetched again each day."
          actions={
            <>
              {st.paused ? (
                <Button onClick={() => saveNow({ pausedUntil: "" })} disabled={save.isPending}>Resume blocking</Button>
              ) : (
                <Button disabled={save.isPending}
                  onClick={() => saveNow({ pausedUntil: new Date(Date.now() + 3600_000).toISOString().replace(/\.\d+Z$/, "Z") })}>
                  Pause for an hour
                </Button>
              )}
              <Button onClick={() => refresh.mutate()} disabled={refresh.isPending || dirty}>
                {refresh.isPending ? "Fetching…" : "Fetch lists now"}
              </Button>
            </>
          }>
          <div className="max-w-2xl space-y-3">
            {draft.blocklists.map((b, i) => {
              const live = st.lists.find((l) => l.id === b.id);
              return (
                <div key={b.id || i} className="flex items-start gap-3">
                  <Toggle className="mt-1" checked={b.enabled} aria-label={`Use ${b.name || b.url}`}
                    onChange={(on) => edit({ blocklists: draft.blocklists.map((x, j) => (j === i ? { ...x, enabled: on } : x)) })} />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm text-ink">{b.name || b.url}</p>
                    <p className="truncate font-mono text-xs text-ink-muted">{b.url}</p>
                    <p className={`text-xs ${live?.error ? "text-warn" : "text-ink-muted"}`}>
                      {live?.error
                        ? live.error
                        : live?.fetchedAt
                          ? `${live.rules.toLocaleString()} rules · fetched ${formatDateTime(live.fetchedAt)}`
                          : b.enabled ? "Not fetched yet — save, and fog fetches it." : "Off"}
                    </p>
                  </div>
                  <Hint text="Remove">
                    <Button variant="ghost" aria-label={`Remove ${b.name || b.url}`}
                      onClick={() => edit({ blocklists: draft.blocklists.filter((_, j) => j !== i) })}>
                      <Trash2 className="size-4" aria-hidden />
                    </Button>
                  </Hint>
                </div>
              );
            })}
            <AddList onAdd={(url) => edit({ blocklists: [...draft.blocklists, { id: "", name: "", url, enabled: true }] })} />
            <TextArea label="Your own rules" rows={4} spellCheck={false}
              placeholder={"||ads.example^\n@@||allowed.example^"}
              hint="One per line, in the lists' own syntax: ||name^ blocks a name and everything under it; @@||name^ lets it through a list that blocks it."
              value={draft.rules.join("\n")} onChange={(e) => edit({ rules: e.target.value.split("\n") })} />
          </div>
        </Section>

        <Section id="upstream" title="Upstream"
          description="Where everything fog doesn't answer itself is sent. Tried in order.">
          <div className="max-w-2xl space-y-4">
            <TextArea label="Resolvers" rows={3} spellCheck={false}
              hint="One per line: an address like 9.9.9.9, or encrypted as https://1.1.1.1/dns-query or tls://1.1.1.1. Encrypted is worth choosing: nobody between the house and the resolver can read or change the questions."
              value={draft.upstreams.join("\n")} onChange={(e) => edit({ upstreams: e.target.value.split("\n") })} />
            <Field label="For home-only names" placeholder="192.168.1.1 (your router)"
              hint="Names like printer.lan or a bare hostname are never sent to the Internet. With your router's address here, they are asked there; left empty, they are answered “no such name” unless a rewrite covers them."
              value={draft.localUpstream} onChange={(e) => edit({ localUpstream: e.target.value })} />
          </div>
        </Section>

        <QueriesSection counts={st.counts} since={st.since} />

        <ImportSection onApplied={(data) => { setEdits(null); qc.setQueryData(dnsQuery.queryKey, data); }} />
      </div>
    </SettingsPage>
  );
}

function AddList({ onAdd }: { onAdd: (url: string) => void }) {
  const [url, setUrl] = useState("");
  return (
    <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); if (url.trim()) { onAdd(url.trim()); setUrl(""); } }}>
      <div className="min-w-0 flex-1">
        <Field label="Add a list" placeholder="https://…/list.txt" value={url} onChange={(e) => setUrl(e.target.value)} />
      </div>
      <Button type="submit" disabled={!url.trim()}>Add</Button>
    </form>
  );
}

// What fog would answer for a name — and, beside it, what another server
// answers. It is how a move from another DNS server is checked before the
// router is changed.
function LookupSection({ listening }: { listening: string }) {
  const [name, setName] = useState("");
  const [other, setOther] = useState("");
  const look = useMutation({
    mutationFn: () => post<DnsLookup>("/api/dns/lookup", { name: name.trim(), other: other.trim() }),
  });
  const res = look.data;
  return (
    <Section id="try" title="Try a name"
      description={`What fog ${listening ? "answers" : "would answer"} for a name, beside another DNS server's answer if you name one — the one the house uses today, say.`}>
      <form className="flex max-w-2xl flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); if (name.trim()) look.mutate(); }}>
        <div className="min-w-0 flex-1">
          <Field label="Name" placeholder="photos.example.com" value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="w-48">
          <Field label="Compare with" placeholder="192.168.1.11" value={other} onChange={(e) => setOther(e.target.value)} />
        </div>
        <Button type="submit" disabled={!name.trim() || look.isPending}>{look.isPending ? "Asking…" : "Look up"}</Button>
      </form>
      {look.isError && <p className="text-sm text-warn">{errorText(look.error, "The lookup failed.")}</p>}
      {res && !look.isPending && (
        <div className="grid max-w-2xl gap-3 sm:grid-cols-2">
          <Answer who="Fog" r={res.fog} />
          {res.other && <Answer who={other.trim() || "The other server"} r={res.other} />}
          {res.other && (
            <p className="text-xs text-ink-muted sm:col-span-2">
              {sameAnswer(res.fog, res.other)
                ? "Both give the same answer."
                : res.fog.result === "blocked" || res.fog.result === "rewrite" || res.fog.result === "fog"
                  ? "They differ, and fog's answer is one you set up here."
                  : "They differ. A name served from several addresses can differ between two lookups; a rewrite or a blocked name missing on one side is worth a look."}
            </p>
          )}
        </div>
      )}
    </Section>
  );
}

function sameAnswer(a: DnsLookupResult, b: DnsLookupResult) {
  return a.status === b.status && [...a.answers].sort().join(",") === [...b.answers].sort().join(",");
}

function Answer({ who, r }: { who: string; r: DnsLookupResult }) {
  return (
    <div className="rounded-md border border-hair px-3 py-2">
      <p className="text-xs text-ink-muted">{who}</p>
      <p className="break-all font-mono text-sm text-ink">{r.answers.length > 0 ? r.answers.join(", ") : r.status}</p>
      <p className="text-xs text-ink-muted">
        {r.error
          ? r.error
          : [r.result ? RESULT_LABELS[r.result] ?? r.result : "", r.rule ?? "", `${r.ms.toFixed(1)} ms`].filter(Boolean).join(" · ")}
      </p>
    </div>
  );
}

// The answers a query can get, for the strip's "Answered" filter.
const QUERY_FIELDS: FilterField<DnsQuery>[] = [
  {
    key: "result",
    label: "Answered",
    kind: "choice",
    options: Object.entries(RESULT_LABELS).map(([value, label]) => ({ value, label })),
    value: (q) => q.result,
    blank: false,
  },
  { key: "client", label: "Device", kind: "text", value: (q) => q.client, placeholder: "192.168.1.20" },
];

// The server keeps the newest queries and can narrow them to blocked ones
// (?blocked=1), which reaches further back than the newest 100 of all. Any
// other filter narrows the newest 100 here.
function blockedOnly(conditions: readonly Condition[], matchAll: boolean): boolean {
  return conditions.some((c) => c.field === "result" && c.operator === "equals" && c.value === "blocked") && (matchAll || conditions.length === 1);
}

function QueriesSection({ counts, since }: { counts: Record<string, number>; since?: string }) {
  // The filter is the table's, so it sits on the table's strip, not the
  // section's line; ?c.result=equals:blocked is what "Blocked only" was.
  const filters = useUrlConditions({ fields: ["result", "client"] });
  const [search, setSearch] = useState("");
  const blocked = blockedOnly(filters.conditions, filters.matchAll);
  const queries = useQuery({
    queryKey: ["dns", "queries", blocked],
    queryFn: () => get<DnsQueries>(`/api/dns/queries?limit=100${blocked ? "&blocked=1" : ""}`),
    refetchInterval: 10_000,
  });
  const total = Object.values(counts).reduce((a, b) => a + b, 0);
  const blockedCount = counts.blocked ?? 0;
  const needle = search.trim().toLowerCase();
  const rows = useMemo(
    () =>
      applyConditions(queries.data?.queries ?? [], QUERY_FIELDS, filters.conditions, filters.matchAll)
        .filter((q) => !needle || q.name.toLowerCase().includes(needle) || q.client.toLowerCase().includes(needle))
        .map((q, i) => ({ ...q, key: `${q.at}-${i}` })),
    [queries.data, filters.conditions, filters.matchAll, needle],
  );
  const filtered = filters.conditions.length > 0 || Boolean(needle);
  return (
    <Section id="queries" title="Recent queries"
      description={
        total > 0
          ? `${total.toLocaleString()} answered${since ? ` since ${formatDateTime(since)}` : ""}, ${blockedCount.toLocaleString()} of them blocked (${((100 * blockedCount) / total).toFixed(1)}%). Kept in memory only, and gone when fog restarts.`
          : "What devices ask, and how each was answered. Kept in memory only, and gone when fog restarts."
      }>
      <TableFrame
        top="3.5rem" // under the page header (Layout), which sticks too
        toolbar={
          <TableFilterBar
            fields={QUERY_FIELDS}
            {...filters}
            search={{ value: search, onChange: setSearch, placeholder: "Search names and devices…" }}
            count={queries.data ? rows.length : undefined}
            noun="query"
            plural="queries"
          />
        }
      >
        <DataTable
          caption="Recent DNS queries"
          rows={rows}
          rowKey={(q) => q.key}
          density="compact"
          loading={queries.isLoading}
          filtered={filtered}
          empty="No queries yet."
          noMatch={blocked && !needle && filters.conditions.length === 1 ? "Nothing has been blocked yet." : "No recent queries match."}
          columns={[
            { key: "at", header: "Time", className: "whitespace-nowrap text-xs text-ink-muted", cell: (q) => new Date(q.at).toLocaleTimeString() },
            {
              key: "name",
              header: "Name",
              className: "max-w-xs truncate font-mono text-xs text-ink",
              cell: (q) => (
                <span title={q.name}>
                  {q.name} {q.type !== "A" && <span className="text-ink-muted">{q.type}</span>}
                </span>
              ),
            },
            { key: "client", header: "Device", className: "whitespace-nowrap font-mono text-xs text-ink-muted", cell: (q) => q.client },
            {
              key: "result",
              header: "Answered",
              className: "text-xs",
              cellClassName: (q) => (q.result === "blocked" || q.result === "failed" ? "text-warn" : "text-ink-muted"),
              cell: (q) => (
                <span title={q.rule ? `${q.rule}${q.list ? ` — ${q.list}` : ""}` : undefined}>
                  {RESULT_LABELS[q.result] ?? q.result}
                  {q.list && <span className="text-ink-muted"> · {q.list}</span>}
                </span>
              ),
            },
          ]}
        />
      </TableFrame>
    </Section>
  );
}

// Bring an AdGuard Home's rewrites, lists, rules and upstreams across. The
// password is sent for this one read and kept nowhere.
function ImportSection({ onApplied }: { onApplied: (view: DnsView) => void }) {
  const [url, setUrl] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [found, setFound] = useState<DnsAdGuardImport | null>(null);
  const [done, setDone] = useState(false);
  const run = useMutation({
    mutationFn: (apply: boolean) => post<DnsImport>("/api/dns/import/adguard", { url: url.trim(), username, password, apply }),
    onSuccess: (data) => {
      setFound(data.found);
      if (data.applied && data.view) {
        setDone(true);
        setPassword("");
        onApplied(data.view);
      }
    },
  });
  return (
    <Section id="adguard" title="Move from AdGuard Home"
      description="Reads an AdGuard Home's rewrites, blocklists, rules and upstreams through its own web interface and adds them here. Nothing here is overwritten, and nothing is changed on AdGuard Home.">
      <form className="grid max-w-2xl gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); setDone(false); run.mutate(false); }}>
        <Field label="Address" placeholder="http://192.168.1.11" value={url} onChange={(e) => setUrl(e.target.value)} />
        <Field label="Username" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} />
        <Field label="Password" type="password" autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} />
        <div className="sm:col-span-3">
          <Button type="submit" disabled={!url.trim() || run.isPending}>{run.isPending ? "Reading…" : "See what it has"}</Button>
        </div>
      </form>
      {run.isError && <p className="text-sm text-warn">{errorText(run.error, "AdGuard Home couldn't be read.")}</p>}
      {found && (
        <div className="max-w-2xl space-y-2">
          <p className="text-sm text-ink">
            {done ? "Added: " : "Found: "}
            {found.rewrites.length} rewrite{found.rewrites.length === 1 ? "" : "s"}, {found.blocklists.length} blocklist
            {found.blocklists.length === 1 ? "" : "s"}, {found.rules.length} rule{found.rules.length === 1 ? "" : "s"} of your own
            {found.upstreams.length > 0 && `, ${found.upstreams.length} upstream${found.upstreams.length === 1 ? "" : "s"}`}.
          </p>
          {found.skipped.length > 0 && (
            <ul className="list-disc space-y-1 pl-5 text-xs text-warn">
              {found.skipped.map((s) => <li key={s}>{s}</li>)}
            </ul>
          )}
          {done ? (
            <p className="text-sm text-ink-muted">
              Now try a few names above against AdGuard Home's address, then switch the router over. AdGuard Home can
              stay running until you are sure.
            </p>
          ) : (
            <Button variant="primary" onClick={() => run.mutate(true)} disabled={run.isPending}>Add these to fog</Button>
          )}
        </div>
      )}
    </Section>
  );
}
