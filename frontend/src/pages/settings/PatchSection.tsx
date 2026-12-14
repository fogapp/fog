// Patch, the public registry of recipes: where this fog finds fixes and
// features other people made for its apps, and publishes its own. Browsing
// needs nothing; publishing, sharing a fit, beacons and the mechanic's
// known-fixes lookup need this fog connected to a Patch account: Connect
// opens Patch's authorize page with this fog's code already in the link,
// the operator approves it there, and from then on fog signs what it says
// with a key that never leaves this box.

import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { del, post, put, type PatchEnrollment, type PatchLink } from "../../api";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import Field from "../../components/Field";
import SettingRow, { SettingRows } from "../../components/SettingRow";
import { Section } from "../../components/Section";
import { useErrorLine } from "../../lib/useErrorLine";
import { patchLinkQueryKey, usePatchLink } from "../maintenance/Patch";

export default function PatchSection() {
  const qc = useQueryClient();
  const q = usePatchLink();
  const [url, setUrl] = useState<string | null>(null);
  const err = useErrorLine();
  const set = (l: PatchLink) => qc.setQueryData(patchLinkQueryKey, l);
  const save = useMutation({
    mutationFn: () => put<PatchLink>("/api/maintenance/patch", { url }),
    onMutate: err.clear,
    onSuccess: (l) => { setUrl(null); set(l); },
    onError: err.fail("Couldn't save Patch's address"),
  });
  // The tab is opened in the click itself, before Patch answers: a window
  // opened after an await is one browsers block as a popup.
  const enroll = useMutation({
    mutationFn: (_tab: Window | null) => post<PatchEnrollment>("/api/maintenance/patch/enroll", {}),
    onMutate: err.clear,
    onSuccess: (e, tab) => {
      if (tab) {
        tab.opener = null;
        tab.location.href = e.approveUrl;
      }
      q.refetch();
    },
    onError: (e, tab) => {
      tab?.close();
      err.fail("Patch couldn't be reached")(e);
    },
  });
  const forget = useMutation({
    mutationFn: () => del<PatchLink>("/api/maintenance/patch"),
    onMutate: err.clear,
    onSuccess: set,
    onError: err.fail("Couldn't disconnect"),
  });
  const pending = q.data?.pending;
  // While the operator approves on Patch, ask every five seconds. A denied or
  // expired enrollment is over: fog dropped it, so show why and stop.
  useEffect(() => {
    if (!pending) return;
    const t = setInterval(() => {
      post<PatchLink>("/api/maintenance/patch/enroll/poll", {}).then(set, (e) => {
        q.refetch().then((r) => {
          if (!r.data?.pending) err.fail("Not connected")(e);
        });
      });
    }, 5000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pending?.userCode]);

  return (
    <Section id="patch" title="Patch">
      {q.isPending && <Loading label="Loading…" />}
      {q.isError && <LoadError label="Couldn't load the Patch connection." error={q.error} onRetry={() => q.refetch()} />}
      {q.data && (
        <SettingRows>
          <SettingRow
            label="Connection"
            hint="Patch is the public registry of fixes and features for the apps fog builds from source. Connect to publish your local patches there, and so the mechanic can look for known fixes; installing from Patch works either way."
          >
            {q.data.enrolled ? (
              <div className="flex items-center gap-2 text-sm">
                <span className="text-ok">Connected</span>
                <Button size="sm" variant="ghost" disabled={forget.isPending} onClick={() => forget.mutate()}>Disconnect</Button>
              </div>
            ) : pending ? (
              <div className="space-y-1 text-sm">
                <p>
                  Authorize this fog on Patch: it shows the code <span className="font-mono text-base font-semibold text-ink">{pending.userCode}</span>.{" "}
                  <a className="text-accent hover:underline" href={pending.approveUrl || pending.verificationUrl} target="_blank" rel="noreferrer">Open Patch ↗</a>
                </p>
                <p className="text-xs text-ink-muted">
                  Waiting for you to authorize it… If the link won't open, enter the code at {pending.verificationUrl}.
                </p>
              </div>
            ) : (
              <Button size="sm" variant="primary" disabled={enroll.isPending} onClick={() => enroll.mutate(window.open("", "_blank"))}>
                {enroll.isPending ? "Connecting…" : "Connect to Patch"}
              </Button>
            )}
          </SettingRow>
          <SettingRow label="Address" hint="Another Patch: a mirror, or one of your own. Moving disconnects this fog from the one it was connected to.">
            <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
              <Field label="Patch's address" value={url ?? q.data.url} onChange={(e) => setUrl(e.target.value)} />
              {url !== null && url !== q.data.url && <Button size="sm" type="submit" disabled={save.isPending}>Save</Button>}
            </form>
          </SettingRow>
        </SettingRows>
      )}
      <ErrorLine error={err.error} />
    </Section>
  );
}
