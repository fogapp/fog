// Settings › Server › Activity log: the audit trail — who did what on this
// server, and when, newest first. The newest 200 entries load with the
// page and "Show older" reads back from there. The two narrowing controls
// work on what is loaded: who acted, and words in what they did.

import { useMemo, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { get, type AuditEntry } from "../../api";
import { LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import { FilterInput, Select } from "../../components/Field";
import { auditTone } from "../../lib/audit";
import { formatDateTime } from "../../lib/format";
import { Dot } from "../app/cockpit";
import { SettingsPage } from "./Frame";
import { DataTable, type Column } from "@/fog-ui/fog/data-table";

const PAGE = 200;

const COLUMNS: Column<AuditEntry>[] = [
  {
    key: "at",
    header: "When",
    className: "whitespace-nowrap font-mono text-hint text-ink-muted",
    cell: (e) => <span title={e.detail || undefined}>{formatDateTime(e.at)}</span>,
  },
  { key: "actor", header: "Who", className: "whitespace-nowrap text-ink", cell: (e) => e.actor },
  {
    key: "action",
    header: "What",
    cell: (e) => {
      const tone = auditTone(e.action);
      return (
        <span className="flex items-center gap-2" title={e.detail || undefined}>
          <Dot tone={tone === "warn" ? "warn" : tone === "ok" ? "ok" : "off"} />
          <span className="font-mono text-hint text-ink">{e.action}</span>
          {e.subject && <span className="min-w-0 truncate text-ink-muted">{e.subject}</span>}
        </span>
      );
    },
  },
];

export default function Activity() {
  const audit = useInfiniteQuery({
    queryKey: ["audit"],
    queryFn: ({ pageParam }) => get<AuditEntry[]>(pageParam ? `/api/audit?before=${pageParam}` : "/api/audit"),
    initialPageParam: 0,
    // A short page is the end of the log.
    getNextPageParam: (last) => (last.length < PAGE ? undefined : last[last.length - 1].id),
  });
  const [who, setWho] = useState("");
  const [q, setQ] = useState("");

  const entries = useMemo(() => audit.data?.pages.flat() ?? [], [audit.data]);
  const actors = useMemo(() => [...new Set(entries.map((e) => e.actor))].sort(), [entries]);
  const needle = q.trim().toLowerCase();
  const rows = entries.filter(
    (e) => (!who || e.actor === who) && (!needle || e.action.toLowerCase().includes(needle) || e.subject.toLowerCase().includes(needle)),
  );

  return (
    <SettingsPage>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center gap-3">
          <FilterInput value={q} onChange={setQ} label="Filter by action or subject" placeholder="Filter by action or subject…" />
          <Select value={who} onChange={(e) => setWho(e.target.value)} aria-label="Who acted">
            <option value="">Everyone</option>
            {actors.map((a) => (
              <option key={a} value={a}>{a}</option>
            ))}
          </Select>
          {audit.data && (
            <span className="ml-auto text-hint tabular-nums text-ink-muted">
              {rows.length === entries.length ? `${entries.length} entries` : `${rows.length} of ${entries.length} entries`}
            </span>
          )}
        </div>

        {audit.isPending && <Loading label="Loading activity…" />}
        {audit.isError && <LoadError label="Couldn't load the activity log." error={audit.error} onRetry={() => audit.refetch()} />}
        {audit.data && (
          <div className="overflow-hidden rounded-lg border border-veil-edge bg-veil">
            <DataTable
              caption="Activity log"
              columns={COLUMNS}
              rows={rows}
              rowKey={(e) => String(e.id)}
              filtered={rows.length < entries.length || Boolean(needle) || Boolean(who)}
              empty="No activity yet."
              noMatch="Nothing loaded matches — clear the filters, or show older entries."
              tableClassName="text-cell"
            />
          </div>
        )}
        {audit.hasNextPage && (
          <Button onClick={() => audit.fetchNextPage()} disabled={audit.isFetchingNextPage}>
            {audit.isFetchingNextPage ? "Loading…" : "Show older"}
          </Button>
        )}
      </div>
    </SettingsPage>
  );
}
