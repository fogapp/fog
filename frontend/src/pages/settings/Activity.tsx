// Settings › Server › Activity log: the audit trail — who did what on this
// server, and when, newest first. The newest 200 entries load with the
// page and "Show older" reads back from there. The strip's filter (who
// acted) and its search (words in what they did) work on what is loaded.

import { useMemo, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { get, type AuditEntry } from "../../api";
import { LoadError, Loading } from "../../components/Async";
import { auditTone } from "../../lib/audit";
import { formatDateTime } from "../../lib/format";
import { Dot } from "../app/cockpit";
import { SettingsPage } from "./Frame";
import { DataTable, type Column } from "@/fog-ui/fog/data-table";
import { applyConditions } from "@/fog-ui/fog/table-engine";
import { TableFilterBar, TableFrame, type FilterField } from "@/fog-ui/fog/table-filter-bar";
import { LoadMore } from "@/fog-ui/fog/table-toolbar";
import { useUrlConditions } from "../../lib/useUrlConditions";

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
  const filters = useUrlConditions({ fields: ["who"] });
  const [q, setQ] = useState("");

  const entries = useMemo(() => audit.data?.pages.flat() ?? [], [audit.data]);
  const fields = useMemo<FilterField<AuditEntry>[]>(() => {
    const actors = [...new Set(entries.map((e) => e.actor))].sort();
    return [{ key: "who", label: "Who", kind: "choice", options: actors.map((a) => ({ value: a, label: a })), value: (e) => e.actor, blank: false }];
  }, [entries]);
  const needle = q.trim().toLowerCase();
  const rows = applyConditions(entries, fields, filters.conditions, filters.matchAll).filter(
    (e) => !needle || e.action.toLowerCase().includes(needle) || e.subject.toLowerCase().includes(needle),
  );

  return (
    <SettingsPage>
      {audit.isPending && <Loading label="Loading activity…" />}
      {audit.isError && <LoadError label="Couldn't load the activity log." error={audit.error} onRetry={() => audit.refetch()} />}
      {audit.data && (
        <TableFrame
          top="3.5rem" // under the page header (Layout), which sticks too
          toolbar={
            <TableFilterBar
              fields={fields}
              {...filters}
              search={{ value: q, onChange: setQ, placeholder: "Filter by action or subject…" }}
              count={rows.length}
              noun="entry"
              plural="entries"
            />
          }
          footer={
            audit.hasNextPage ? (
              <LoadMore hasMore onLoadMore={() => audit.fetchNextPage()} loading={audit.isFetchingNextPage} label="Show older" />
            ) : null
          }
        >
          <DataTable
            caption="Activity log"
            columns={COLUMNS}
            rows={rows}
            rowKey={(e) => String(e.id)}
            filtered={filters.conditions.length > 0 || Boolean(needle)}
            empty="No activity yet."
            noMatch="Nothing loaded matches — clear the filters, or show older entries."
            tableClassName="text-cell"
          />
        </TableFrame>
      )}
    </SettingsPage>
  );
}
