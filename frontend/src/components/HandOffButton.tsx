// "Investigate", for an error Devop takes (InvestigateButton decides): it
// asks Devop to work the error at the source repository instead of the
// mechanic patching it here. Once handed over, it says where Devop is with
// it and links to Devop's issue. Nothing shows without a Devop installed.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, post, type HandoffView } from "../api";
import { handoffsQuery, maintenanceSettingsQuery } from "../queries";
import { errorText } from "./Async";
import Button from "./Button";

function standing(list: HandoffView[] | undefined, source: string) {
  return list?.find((h) => h.source === source && h.status === "standing");
}

/** Where Devop is with a handed-over problem, in a few words. */
function handoffWord(h: HandoffView): string {
  const issue = h.devop?.issue;
  if (!issue) return h.devop?.state === "unwatched" ? "Devop isn't watching this app" : "Handed to Devop";
  const fix = issue.fix;
  if (fix?.kind === "fix") {
    if (fix.state === "merged") return h.watchCommit ? "Devop's fix is deployed; watching" : "Devop merged a fix";
    if (fix.state === "proposed" || fix.state === "verified") return `Devop opened pull request #${fix.pull_number}`;
    if (fix.state === "drafting") return "Devop is writing a fix";
  }
  const run = issue.investigation;
  if (run?.status === "queued" || run?.status === "running") return "Devop is investigating";
  const report = run?.report;
  if (report?.classification === "not_a_problem") return "Devop: not a problem";
  if (report?.fix?.owner === "person") return "Devop: needs a person";
  if (report) return "Devop investigated";
  return "Handed to Devop";
}

export default function HandOffButton({ source }: { source: string }) {
  const qc = useQueryClient();
  const settings = useQuery(maintenanceSettingsQuery);
  const handoffs = useQuery({ ...handoffsQuery, enabled: !!settings.data?.devop });
  const refresh = () => qc.invalidateQueries({ queryKey: handoffsQuery.queryKey });
  const hand = useMutation({
    mutationFn: () => post<HandoffView>("/api/maintenance/handoffs", { source }),
    onSuccess: refresh,
  });
  const takeBack = useMutation({
    mutationFn: (id: number) => del<HandoffView>(`/api/maintenance/handoffs/${id}`),
    onSuccess: refresh,
  });
  if (!settings.data?.devop) return null;
  const h = standing(handoffs.data, source);
  if (!h) {
    return (
      <Button
        size="sm"
        onClick={() => hand.mutate()}
        disabled={hand.isPending}
        title={hand.error ? errorText(hand.error, "Couldn't send it to Devop") : "Send it to Devop, which finds the cause and fixes it in the app's repository by pull request"}
      >
        {hand.isPending ? "Sending to Devop…" : hand.error ? "Investigate (failed — retry)" : "Investigate"}
      </Button>
    );
  }
  const url = h.devop?.issue?.url;
  const pill = "rounded-full border border-accent/30 px-2 py-0.5 text-xs text-accent";
  return (
    <>
      {url?.startsWith("http") ? (
        <a href={url} target="_blank" rel="noreferrer" className={pill} title={h.error || undefined}>
          {handoffWord(h)}
        </a>
      ) : (
        <span className={pill} title={h.error || undefined}>
          {handoffWord(h)}
        </span>
      )}
      <Button size="sm" onClick={() => takeBack.mutate(h.id)} disabled={takeBack.isPending} title="Withdraw it from Devop; the error is this server's to deal with again">
        Take back
      </Button>
    </>
  );
}

/** What Devop concluded about a handed-over problem, once it has an opinion. */
export function DevopOpinion({ source }: { source: string }) {
  const settings = useQuery(maintenanceSettingsQuery);
  const handoffs = useQuery({ ...handoffsQuery, enabled: !!settings.data?.devop });
  const h = standing(handoffs.data, source);
  const issue = h?.devop?.issue;
  const report = issue?.investigation?.report;
  if (!h || !report) return null;
  const pull = issue?.fix?.pull_url;
  return (
    <div className="rounded-lg border border-veil-edge px-3 py-2 text-sm">
      <p className="text-xs text-ink-muted">Devop's reading ({report.confidence.replace("_", " ")})</p>
      <p className="mt-1 break-words text-ink">{report.summary}</p>
      {report.fix?.description && <p className="mt-1 break-words text-ink-muted">{report.fix.description}</p>}
      {pull?.startsWith("http") && (
        <a href={pull} target="_blank" rel="noreferrer" className="mt-1 inline-block text-xs text-accent">
          Pull request #{issue?.fix?.pull_number}
        </a>
      )}
    </div>
  );
}
