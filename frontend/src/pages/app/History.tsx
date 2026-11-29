// The history tab: past deploys with their logs, and config revisions to
// roll back to. Two different questions — "what happened to this app" and
// "what has it been configured as" — so they're two tabs rather than two
// tables you scroll past each other to reach.

import { useMutation } from "@tanstack/react-query";
import { post, type AppDetail as AppDetailT } from "../../api";
import { ErrorLine } from "../../components/Async";
import { TabList, TabPanel, Tabs, useTabParam } from "../../components/Tabs";
import { DataTable } from "@/fog-ui/fog/data-table";
import { useErrorLine } from "../../lib/useErrorLine";
import { formatDateTime } from "../../lib/format";

const TABS = ["deploys", "revisions"] as const;

export function History({ name, detail, onAction }: { name: string; detail: AppDetailT; onAction: () => Promise<unknown> }) {
  const [tab, setTab] = useTabParam(TABS);
  const err = useErrorLine();
  const rollback = useMutation({
    mutationFn: (rev: number) => post(`/api/apps/${name}/actions`, { action: "rollback", rev }),
    onMutate: err.clear,
    onSuccess: onAction,
    onError: err.fail("Rollback failed"),
  });

  return (
    <Tabs value={tab} onChange={setTab} className="space-y-4">
      <TabList
        label="History view"
        items={[
          { id: "deploys", label: "Deploys", count: detail.deploys.length },
          { id: "revisions", label: "Config revisions", count: detail.revisions.length },
        ]}
      />

      <ErrorLine error={err.error} />

      <TabPanel value={tab}>
        {tab === "deploys" ? (
          detail.deploys.length === 0 ? (
            <Empty>No deploys yet.</Empty>
          ) : (
            <DataTable
              caption="Deploys"
              rows={detail.deploys}
              rowKey={(d) => String(d.id)}
              inset={false}
              density="compact"
              tableClassName="text-cell"
              detail={(d) =>
                d.log ? (
                  <>
                    {d.logTruncated && (
                      <p className="mb-1 text-xs text-ink-muted">Showing the end of this log; earlier output is trimmed.</p>
                    )}
                    <pre className="max-h-48 overflow-auto rounded border border-hair bg-code p-2 text-xs text-ink-muted">{d.log}</pre>
                  </>
                ) : null
              }
              columns={[
                { key: "started", header: "Started", className: "text-ink-muted", cell: (d) => formatDateTime(d.startedAt) },
                { key: "rev", header: "Revision", className: "text-ink-muted", cell: (d) => `rev ${d.rev}` },
                {
                  key: "status",
                  header: "Result",
                  cellClassName: (d) => (d.status === "succeeded" ? "text-accent" : "text-warn"),
                  cell: (d) => d.status,
                },
                { key: "actor", header: "By", className: "text-ink-muted", cell: (d) => d.actor },
              ]}
            />
          )
        ) : detail.revisions.length === 0 ? (
          <Empty>No config revisions yet — the first save of this app's config starts the list.</Empty>
        ) : (
          <DataTable
            caption="Config revisions"
            rows={detail.revisions}
            rowKey={(r) => String(r.id)}
            inset={false}
            density="compact"
            tableClassName="text-cell"
            columns={[
              {
                key: "rev",
                header: "Revision",
                className: "pl-0 text-ink-muted",
                cell: (r) => (
                  <>
                    rev {r.rev}
                    {r.rev === detail.app.currentRev && (
                      <span className="ml-2 rounded-full bg-fog-700 px-1.5 py-0.5 text-[10px] font-medium text-ink">current</span>
                    )}
                  </>
                ),
              },
              { key: "saved", header: "Saved", className: "text-ink-muted", cell: (r) => formatDateTime(r.createdAt) },
              { key: "comment", header: "Comment", className: "text-ink-muted", cell: (r) => r.comment || "—" },
              { key: "actor", header: "By", className: "text-ink-muted", cell: (r) => r.actor },
              {
                key: "actions",
                header: "",
                srHeader: "Actions",
                align: "right",
                className: "pr-0",
                cell: (r) =>
                  r.rev !== detail.app.currentRev ? (
                    <button onClick={() => rollback.mutate(r.rev)} disabled={rollback.isPending}
                      className="text-xs text-ink-muted hover:text-ink disabled:opacity-50">
                      {rollback.isPending && rollback.variables === r.rev ? "deploying…" : "deploy this"}
                    </button>
                  ) : null,
              },
            ]}
          />
        )}
      </TabPanel>
    </Tabs>
  );
}

function Empty({ children }: { children: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-dashed border-edge p-8 text-center text-sm text-ink-muted">
      {children}
    </div>
  );
}
