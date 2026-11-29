// A config change the mechanic proposes in place of a patch: fields of one or
// more apps' specs. The plan shows each field it moves, the wires between
// apps it opens or closes, and what probation will hold it to. Once applied
// it is on probation: fog puts every app back by itself if one it can touch
// gets worse, or if what the change was for didn't happen.

import { useMutation } from "@tanstack/react-query";
import { post, type CaseDetail, type ConfigExpect, type ConfigPreview } from "../../api";
import { ErrorLine } from "../../components/Async";
import Button from "../../components/Button";
import { Table, TableBody, TableCell, TableRow } from "@/fog-ui/fog/table";
import { useErrorLine } from "../../lib/useErrorLine";

function expectText(x: ConfigExpect): string {
  if (x.issueGone) return `the issue ${x.issueGone} on ${x.app} clears`;
  if (x.wire) return `the wire ${x.wire} is open`;
  if (x.healthy) return `${x.healthy} is up and healthy`;
  return "nothing";
}

function minutesLeft(until?: string): number | null {
  if (!until) return null;
  const ms = Date.parse(until) - Date.now();
  return Number.isFinite(ms) ? Math.max(0, Math.ceil(ms / 60000)) : null;
}

function Changes({ pv }: { pv: ConfigPreview }) {
  return (
    <div className="space-y-3">
      {pv.steps.map((s) => (
        <div key={s.app} className="space-y-1">
          <p className="text-sm text-ink">
            <span className="font-medium">{s.app}</span>
            <span className="text-ink-muted"> · from revision {s.fromRev}</span>
            {s.access && <span className="ml-2 rounded bg-warn/15 px-1.5 py-0.5 text-[11px] text-warn">access change</span>}
            <span className="ml-2 text-xs text-ink-muted">{s.redeploy ? "redeploys at the version it runs" : "no deploy needed"}</span>
          </p>
          <Table density="compact" inset={false} scroll={false} className="font-mono text-[11px] leading-snug" aria-label={`Changes to ${s.app}`}>
            <TableBody>
              {s.fields.map((f) => (
                <TableRow key={f.path} hover={false} className="border-0 align-top">
                  <TableCell className="w-1/4 py-0.5 pl-0 text-[11px] text-ink">{f.path}</TableCell>
                  <TableCell className="w-[37%] break-all py-0.5 text-[11px] text-warn line-through decoration-warn/50">{f.before || "(none)"}</TableCell>
                  <TableCell className="break-all py-0.5 pr-0 text-[11px] text-accent">{f.after || "(none)"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      ))}
      {((pv.wiresAdded?.length ?? 0) > 0 || (pv.wiresRemoved?.length ?? 0) > 0) && (
        <div className="text-xs">
          <p className="text-ink-muted">Between apps</p>
          {pv.wiresAdded?.map((w) => <p key={w} className="font-mono text-accent">+ {w}</p>)}
          {pv.wiresRemoved?.map((w) => <p key={w} className="font-mono text-warn">− {w}</p>)}
        </div>
      )}
      <p className="text-xs text-ink-muted">
        Probation watches {pv.watch.join(", ")}
        {pv.expect && pv.expect.length > 0 && <>, and keeps the change only if {pv.expect.map(expectText).join(", and ")}</>}.
      </p>
    </div>
  );
}

export default function ConfigPanel({ detail, onCase }: { detail: CaseDetail; onCase: (d: CaseDetail) => void }) {
  const c = detail.case;
  const prop = detail.configProposal;
  const plan = detail.plan?.config ? detail.plan : undefined;
  const prob = detail.probation;
  const err = useErrorLine();
  const base = `/api/maintenance/cases/${c.id}`;
  const useAct = (path: string, body: unknown, fallback: string) =>
    useMutation({
      mutationFn: () => post<CaseDetail>(`${base}/${path}`, body),
      onMutate: err.clear,
      onSuccess: (d) => { onCase(d); },
      onError: err.fail(fallback),
    });
  const make = useAct("plan", {}, "Couldn't make the plan");
  const approve = useAct("approve", { hash: plan?.hash }, "Couldn't apply the plan");
  const revert = useAct("revert", {}, "Couldn't put the change back");
  const keep = useAct("keep", {}, "Couldn't keep the change");
  const canPlan = !c.running && (c.status === "proposed" || c.status === "waiting" || c.status === "planned") && !prob?.outcome;
  const left = c.status === "watching" ? minutesLeft(c.watchUntil) : null;
  if (!prop) return null;
  return (
    <div className="space-y-3 rounded-lg border border-accent/30 p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="flex-1 text-sm font-medium text-ink">Proposed configuration change</h4>
        {canPlan && c.status !== "planned" && (
          <Button size="sm" variant="primary" disabled={make.isPending} onClick={() => make.mutate()}>
            {make.isPending ? "Checking…" : "Make a plan"}
          </Button>
        )}
      </div>
      <div>
        <p className="text-sm text-ink">{prop.summary}</p>
        {prop.reason && <p className="mt-1 whitespace-pre-wrap text-sm text-ink-muted">{prop.reason}</p>}
      </div>
      {!plan && (
        <ul className="space-y-1 font-mono text-[11px] text-ink">
          {prop.changes.map((ch) => (
            <li key={ch.app}>{ch.app}: {JSON.stringify(ch.patch)}</li>
          ))}
        </ul>
      )}
      {plan?.config && <Changes pv={plan.config} />}
      {plan && c.status === "planned" && (
        <div className="space-y-2">
          <p className="text-xs text-ink-muted">Plan {plan.hash}: approving runs exactly this.</p>
          <ol className="list-decimal space-y-1 pl-5 text-sm text-ink">
            {plan.steps.map((s, i) => <li key={i}>{s}</li>)}
          </ol>
          <div className="flex gap-2">
            <Button size="sm" variant="primary" disabled={approve.isPending} onClick={() => approve.mutate()}>
              {approve.isPending ? "Starting…" : "Approve and apply"}
            </Button>
            <Button size="sm" disabled={make.isPending} onClick={() => make.mutate()}>Make it again</Button>
          </div>
        </div>
      )}
      {c.status === "applying" && <p className="text-xs text-accent">Applying…</p>}
      {c.status === "watching" && (
        <div className="space-y-2 rounded-md bg-accent/10 p-2">
          <p className="text-sm text-ink">
            On probation{left !== null && <>, {left} minute{left === 1 ? "" : "s"} left</>}. Fog puts it back by itself if something it
            touches gets worse.
          </p>
          <div className="flex gap-2">
            <Button size="sm" disabled={keep.isPending} onClick={() => keep.mutate()}>Keep it now</Button>
            <Button size="sm" variant="ghost" disabled={revert.isPending} onClick={() => revert.mutate()}>Put it back now</Button>
          </div>
        </div>
      )}
      {prob?.outcome && (
        <p className={`text-sm ${prob.outcome === "kept" ? "text-accent" : "text-warn"}`}>
          {prob.outcome === "kept" ? "Kept" : "Put back"}: {prob.why}
          {prob.wrote.length > 0 && (
            <span className="text-ink-muted">
              {" "}({prob.wrote.map((w) => `${w.app} r${w.fromRev}→r${w.rev}${w.putBack ? `→r${w.putBack}` : ""}`).join(", ")})
            </span>
          )}
        </p>
      )}
      <ErrorLine error={err.error} />
    </div>
  );
}
