// The Inbox's "Investigate". On an error Devop takes (`devop`: Devop is
// installed and the app is built from a repository) it hands the error to
// Devop, which works it at the source (HandOffButton). Everywhere else it is
// the way into Maintenance: it opens a case for the mechanic, and once one
// is open, says where it is and links to it — and shows nothing while
// Maintenance is off or the mechanic has no key.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import { post, type CaseView } from "../api";
import { casesQuery, maintenanceProviderQuery, maintenanceSettingsQuery } from "../queries";
import { caseStatusWord } from "../pages/maintenance/caseStatus";
import Button from "./Button";
import HandOffButton from "./HandOffButton";

export default function InvestigateButton({
  source,
  app,
  kind = "fix",
  devop = false,
}: {
  source: string;
  app?: string;
  kind?: "fix" | "port";
  devop?: boolean;
}) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const settings = useQuery(maintenanceSettingsQuery);
  const provider = useQuery(maintenanceProviderQuery);
  const cases = useQuery(casesQuery);
  const open = cases.data?.find((c) => c.source === source && c.status !== "closed" && c.status !== "failed");
  const start = useMutation({
    mutationFn: () => post<CaseView>("/api/maintenance/cases", { source, app, kind }),
    onSuccess: (c) => {
      qc.invalidateQueries({ queryKey: casesQuery.queryKey });
      navigate(`/maintenance?case=${c.id}`);
    },
  });
  const casePill = open && (
    <Link to={`/maintenance?case=${open.id}`} className="rounded-full border border-accent/30 px-2 py-0.5 text-xs text-accent">
      Case {open.id}: {caseStatusWord(open)}
    </Link>
  );
  // Devop's: a case the mechanic already has open still shows beside it.
  if (devop) {
    return (
      <>
        {settings.data?.enabled && casePill}
        <HandOffButton source={source} />
      </>
    );
  }
  if (!settings.data?.enabled) return null;
  if (casePill) return casePill;
  if (!provider.data?.ready) return null;
  return (
    <Button size="sm" onClick={() => start.mutate()} disabled={start.isPending} title={start.error ? String(start.error) : "Ask the mechanic to find the cause and propose a fix"}>
      {start.isPending ? "Opening…" : "Investigate"}
    </Button>
  );
}
