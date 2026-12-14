// The patch a case proposes, and the plan that would apply it. Nothing in
// the patch reaches a running app until the operator approves the plan —
// the frozen list of what will happen, which fog refuses to run if the app
// or its patches changed since it was made.

import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { post, type CaseDetail } from "../../api";
import { ErrorLine } from "../../components/Async";
import Button from "../../components/Button";
import { useErrorLine } from "../../lib/useErrorLine";

export default function PlanPanel({ detail, onCase }: { detail: CaseDetail; onCase: (d: CaseDetail) => void }) {
  const c = detail.case;
  const plan = detail.plan;
  const err = useErrorLine();
  const mod = detail.proposalMod;
  const [showDiff, setShowDiff] = useState(false);
  const base = `/api/maintenance/cases/${c.id}`;
  const make = useMutation({
    mutationFn: () => post<CaseDetail>(`${base}/plan`, {}),
    onMutate: err.clear,
    onSuccess: (d) => { onCase(d); },
    onError: err.fail("Couldn't make the plan"),
  });
  const approve = useMutation({
    mutationFn: () => post<CaseDetail>(`${base}/approve`, { hash: plan?.hash }),
    onMutate: err.clear,
    onSuccess: (d) => { onCase(d); },
    onError: err.fail("Couldn't apply the plan"),
  });
  const share = useMutation({
    mutationFn: () => post<{ revision: number }>(`${base}/share-fit`, {}),
    onMutate: err.clear,
    onError: err.fail("Couldn't share the fit"),
  });
  const fromPatch = c.source?.startsWith("patch:") && (c.status === "watching" || c.status === "closed");
  const canPlan = !c.running && (c.status === "proposed" || c.status === "waiting" || c.status === "planned");
  return (
    <div className="space-y-3 rounded-lg border border-accent/30 p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="flex-1 text-sm font-medium text-ink">
          {mod ? <>Proposed mod <span className="font-mono text-ink-muted">{mod.name}</span></> : "Proposed patch"}
        </h4>
        <Button size="sm" variant="ghost" onClick={() => setShowDiff(!showDiff)}>{showDiff ? "Hide diff" : "Show diff"}</Button>
        {canPlan && c.status !== "planned" && (
          <Button size="sm" variant="primary" disabled={make.isPending} onClick={() => make.mutate()}>
            {make.isPending ? "Planning…" : "Make a plan"}
          </Button>
        )}
      </div>
      {mod?.intent && <p className="text-sm text-ink-muted">{mod.intent}</p>}
      {showDiff && (
        <pre className="max-h-96 overflow-auto rounded-md bg-fog-950 p-3 font-mono text-[11px] leading-snug text-ink">{detail.proposal}</pre>
      )}
      {plan && (c.status === "planned" || c.status === "applying" || c.status === "watching") && (
        <div className="space-y-2">
          <p className="text-xs text-ink-muted">Plan {plan.hash}: approving runs exactly this.</p>
          <ol className="list-decimal space-y-1 pl-5 text-sm text-ink">
            {plan.steps.map((s, i) => <li key={i}>{s}</li>)}
          </ol>
          {plan.envelope && (
            <div className={`rounded-md border p-2 text-xs ${plan.envelope.inside_envelope && plan.envelope.clean ? "border-ok/30 text-ok" : "border-warn/40 text-warn"}`}>
              {plan.envelope.inside_envelope
                ? plan.envelope.clean ? "Patch checked the fit: it stays inside the recipe's envelope, and its scan is clean." : "Patch checked the fit: inside the recipe's envelope, but its scan found problems:"
                : "Patch checked the fit: it goes outside the recipe's envelope:"}
              {plan.envelope.findings.length > 0 && (
                <ul className="mt-1 list-disc pl-5">
                  {plan.envelope.findings.map((f, i) => <li key={i}>{f.message}{f.path ? ` (${f.path}${f.line ? `:${f.line}` : ""})` : ""}</li>)}
                </ul>
              )}
            </div>
          )}
          {c.status === "planned" && (
            <div className="flex gap-2">
              <Button size="sm" variant="primary" disabled={approve.isPending} onClick={() => approve.mutate()}>
                {approve.isPending ? "Starting…" : "Approve and apply"}
              </Button>
              <Button size="sm" disabled={make.isPending} onClick={() => make.mutate()}>Make it again</Button>
            </div>
          )}
          {c.status === "applying" && <p className="text-xs text-accent">Applying…</p>}
        </div>
      )}
      {fromPatch && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-ink-muted">
          {share.data ? (
            <span className="text-ok">Shared with the patch's author as proposed revision {share.data.revision}.</span>
          ) : (
            <>
              <span className="flex-1">This fit holds here. Share it with the patch's author on Patch, so other fogs on this version get it without fitting it again?</span>
              <Button size="sm" disabled={share.isPending} onClick={() => share.mutate()}>{share.isPending ? "Sharing…" : "Share the fit"}</Button>
            </>
          )}
        </div>
      )}
      <ErrorLine error={err.error} />
    </div>
  );
}
