// Settings › Server › Updates: both meanings of the word in one place. Fog's own
// release channel with the self-update trigger comes first — it is the
// update that changes what everything else runs on — and then the apps:
// which have something newer, what their policy does about it, and the
// buttons to check and apply across the fleet.

import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, put, type AppUpdateStatus, type UpdateCheckResponse } from "../../api";
import Button from "../../components/Button";
import Field from "../../components/Field";
import Modal from "../../components/Modal";
import Toggle from "../../components/Toggle";
import { Section } from "../../components/Section";
import { ErrorLine, LoadError, Loading, StaleNote, errorText, phaseOf } from "../../components/Async";
import { timeAgo } from "../../lib/format";
import { paths } from "../../lib/paths";
import { appsKey, useApps } from "../../lib/useApps";
import { useFlash } from "../../lib/useFlash";
import { queuedText, useFogUpdate } from "../../lib/useFogUpdate";
import { useErrorLine } from "../../lib/useErrorLine";
import { SettingsPage } from "./Frame";
import { useSettingsForm } from "./useSettingsForm";
import { selfUpdateQuery, settingsQuery } from "../../queries";
import { DataTable } from "@/fog-ui/fog/data-table";

export default function Updates() {
  return (
    <SettingsPage>
      <FogSection />
      <AppsSection />
    </SettingsPage>
  );
}

const POLICY_LABEL: Record<AppUpdateStatus["policy"], string> = {
  manual: "manual",
  notify: "notify",
  auto: "auto",
};

const updatesStatusKey = ["updates-status"] as const;

// The fleet table: stored facts from the last check, with the check itself
// and the apply as the two verbs. Rows with an update sort first. Deploying
// state comes from the same status poll the sidebar uses, so a row that is
// mid-update greys out here the moment it does there.
function AppsSection() {
  const qc = useQueryClient();
  const [note, flash] = useFlash(6000);
  const status = useQuery({
    queryKey: updatesStatusKey,
    queryFn: () => get<{ apps: AppUpdateStatus[] }>("/api/updates/status"),
    refetchInterval: 30_000,
  });
  const live = useApps({ stats: true, refetchInterval: 5000 });
  const deploying = (name: string) => live.data?.find((a) => a.name === name)?.deploying ?? false;

  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: updatesStatusKey }),
      qc.invalidateQueries({ queryKey: appsKey }),
    ]);

  // The check reports what it found, verbatim: a 200 with three failures
  // is not "everything is up to date".
  const checkAll = useMutation({
    mutationFn: () => post<UpdateCheckResponse>("/api/updates/check"),
    onSuccess: async (res) => {
      await refresh();
      flash(
        res.failed > 0
          ? `Checked ${res.checked} — ${res.updatesAvailable} with updates, ${res.failed} couldn't be checked`
          : res.updatesAvailable > 0
            ? `Checked ${res.checked} — ${res.updatesAvailable} with updates`
            : `Checked ${res.checked} — all up to date`,
      );
    },
    onError: (e) => flash(errorText(e, "Update check failed")),
  });
  // Shift-click on either button skips the pre-update snapshot for that run
  // only, as on the app page: the escape hatch when the snapshot is what
  // fails or hangs. The app's spec is untouched.
  const applyBody = (skipSnapshot: boolean) => (skipSnapshot ? { skipSnapshot } : undefined);
  const update = useMutation({
    mutationFn: ({ name, skipSnapshot }: { name: string; skipSnapshot: boolean }) =>
      post(`/api/apps/${name}/update`, applyBody(skipSnapshot)),
    onSuccess: async (_, { skipSnapshot }) => {
      await refresh();
      if (skipSnapshot) flash("Started without a snapshot");
    },
    onError: (e) => flash(errorText(e, "Update failed")),
  });
  // One at a time, in order, and the count reports what actually started —
  // the engine rejects an update on an app that is already deploying.
  const [applyingAll, setApplyingAll] = useState(false);
  async function updateAll(names: string[], skipSnapshot: boolean) {
    setApplyingAll(true);
    let started = 0;
    const failed: string[] = [];
    for (const name of names) {
      try {
        await post(`/api/apps/${name}/update`, applyBody(skipSnapshot));
        started++;
      } catch (e) {
        failed.push(`${name}: ${errorText(e, "failed")}`);
      }
    }
    await refresh();
    setApplyingAll(false);
    const bare = skipSnapshot ? " without snapshots" : "";
    flash(
      failed.length > 0
        ? `Started ${started} of ${names.length}${bare} — ${failed.join("; ")}`
        : `Started ${started} update${started === 1 ? "" : "s"}${bare}`,
    );
  }

  const rows = [...(status.data?.apps ?? [])].sort((a, b) => Number(b.updateAvailable) - Number(a.updateAvailable));
  const withUpdate = rows.filter((r) => r.updateAvailable && !deploying(r.app)).map((r) => r.app);
  const phase = phaseOf(status, status.data?.apps.length);
  const checkedAt = rows.map((r) => r.checkedAt).filter(Boolean).sort().at(-1);

  return (
    <Section
      id="apps"
      title="Apps"
      description={
        !status.data
          ? undefined
          : withUpdate.length > 0
            ? `${withUpdate.length} app${withUpdate.length === 1 ? " has" : "s have"} something newer.`
            : checkedAt
              ? `Nothing newer as of the last check, ${timeAgo(checkedAt)}.`
              : "No check has run yet."
      }
      actions={
        <>
          {note && <span className="text-xs text-ink-muted">{note}</span>}
          <Button onClick={() => checkAll.mutate()} disabled={checkAll.isPending || applyingAll}>
            {checkAll.isPending ? "Checking…" : "Check all now"}
          </Button>
          {withUpdate.length > 0 && (
            <Button variant="info" onClick={(e) => updateAll(withUpdate, e.shiftKey)} disabled={applyingAll || update.isPending}
              title="Shift-click to update without taking snapshots first">
              {applyingAll ? "Starting…" : `Update all (${withUpdate.length})`}
            </Button>
          )}
        </>
      }
    >
      {phase === "loading" ? (
        <Loading label="Reading update status…" />
      ) : phase === "error" ? (
        <LoadError label="Couldn't read update status." error={status.error} onRetry={() => status.refetch()} />
      ) : phase === "empty" ? (
        <p className="text-sm text-ink-muted">No apps yet.</p>
      ) : (
        <div className="overflow-hidden rounded-lg border border-veil-edge bg-veil">
          <DataTable
            caption="App updates"
            rowKey={(r) => r.app}
            rows={rows}
            tableClassName="text-cell"
            columns={[
              {
                key: "app",
                header: "App",
                cell: (r) => (
                  <>
                    <Link to={paths.app(r.app)} className="font-medium text-ink hover:underline">{r.app}</Link>
                    <span className="ml-2 text-xs text-ink-muted">{r.source}</span>
                  </>
                ),
              },
              {
                key: "status",
                header: "Status",
                className: "text-xs",
                cell: (r) =>
                  deploying(r.app) ? (
                    <span className="text-accent">deploying…</span>
                  ) : r.updateAvailable ? (
                    <span className="rounded-full bg-accent/10 px-2 py-0.5 font-medium text-accent">update available</span>
                  ) : !r.checkedAt ? (
                    <span className="text-ink-muted">not checked yet</span>
                  ) : !r.comparable ? (
                    <span className="text-ink-muted">nothing to compare yet</span>
                  ) : (
                    <span className="text-accent">up to date</span>
                  ),
              },
              { key: "current", header: "Running", hideBelow: "2xl", className: "font-mono text-xs text-ink-muted", cell: (r) => r.current || "—" },
              { key: "available", header: "Available", hideBelow: "2xl", className: "font-mono text-xs text-ink-muted", cell: (r) => r.available || "—" },
              {
                key: "policy",
                header: "Policy",
                className: "text-xs text-ink-muted",
                cell: (r) => (
                  <Link to={paths.app(r.app, "config")} className="hover:underline" title="Edit under Config → Runtime">
                    {POLICY_LABEL[r.policy] ?? r.policy}
                  </Link>
                ),
              },
              { key: "checked", header: "Checked", hideBelow: "4xl", className: "text-xs text-ink-muted", cell: (r) => (r.checkedAt ? timeAgo(r.checkedAt) : "—") },
              {
                key: "actions",
                header: "",
                srHeader: "Actions",
                align: "right",
                cell: (r) => {
                  const busy = (update.isPending && update.variables?.name === r.app) || deploying(r.app);
                  return r.updateAvailable ? (
                    <Button size="sm" variant="info" onClick={(e) => update.mutate({ name: r.app, skipSnapshot: e.shiftKey })} disabled={busy || applyingAll}
                      title="Shift-click to update without taking a snapshot first">
                      {busy ? "…" : "Update"}
                    </Button>
                  ) : null;
                },
              },
            ]}
          />
        </div>
      )}
      {status.isError && status.data && <StaleNote what="this table" />}
    </Section>
  );
}

const secretsKey = ["system-secrets"] as const;

// Fog's own release. The check runs on arrival: the section's whole
// question is "is there something newer", and leaving that behind a
// button meant the answer was never on screen when the page opened. The
// button stays, for asking again after correcting the source or when a
// release has just landed.
function FogSection() {
  const [settingsOpen, setSettingsOpen] = useState(false);

  const check = useQuery({
    ...selfUpdateQuery,
    // Every call is a round trip to the release repository, so a remount
    // or a refocus within the minute answers from the last one instead.
    staleTime: 60_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const status = check.data;
  const fog = useFogUpdate(status?.currentVersion, status?.queued);
  const restart = fog.restart;
  const updating = restart.waiting;
  const queued = fog.queued;
  const checking = check.isFetching;
  // A transport failure and a check that came back carrying an error are
  // different answers; neither may read as "up to date".
  const failed = check.isError ? errorText(check.error, "The update check couldn't be completed.") : "";

  // The saved source, so the section says where it is looking. An empty
  // setting is not proof that nothing is configured — FOG_UPDATE_BASE_URL
  // is the other half — so an empty one says nothing rather than "unset".
  const settings = useQuery(settingsQuery);
  const repo = (settings.data?.update_base_url ?? "").trim();
  const auto = settings.data?.update_auto === "on";
  const qc = useQueryClient();
  const setAuto = useMutation({
    mutationFn: (on: boolean) => put("/api/settings", { update_auto: on ? "on" : "off" }),
    onSettled: () => qc.invalidateQueries({ queryKey: settingsQuery.queryKey }),
  });

  return (
    <Section
      id="fog"
      title="Fog"
      description={repo ? `Checked against ${repo} when this page opens.` : "Checked against the release repository when this page opens."}
      actions={
        <Button size="sm" onClick={() => setSettingsOpen(true)}>Update source</Button>
      }
    >
      <div className="max-w-lg space-y-4">
        <div className="flex flex-wrap items-center gap-3">
          <Button onClick={() => check.refetch()} disabled={checking || updating}>
            {checking ? "Checking…" : status || failed ? "Check again" : "Check for updates"}
          </Button>
          {checking && <Loading label="asking the release repository…" />}
          {!checking && failed && <span className="text-sm text-warn">{failed}</span>}
          {!checking && !failed && status && !updating && (
            <span className={`text-sm ${status.error || status.offline ? "text-warn" : "text-accent"}`}>
              {status.offline
                ? `The Internet is unreachable, so the release source can't be asked. Running ${status.currentVersion}${
                    status.updateAvailable ? `; ${status.latestVersion} was available at the last check` : ""
                  }.`
                : status.error
                ? status.error
                : status.updateAvailable
                  ? `${status.latestVersion} available (running ${status.currentVersion})`
                  : `Up to date (${status.currentVersion})`}
            </span>
          )}
          {status?.updateAvailable && !updating && !checking && !queued && (
            <Button variant="primary" onClick={() => void fog.apply()} disabled={fog.starting}>
              {fog.starting ? "Starting…" : "Update & restart"}
            </Button>
          )}
        </div>
        {queued && !updating && (
          <div className="flex flex-wrap items-center gap-3">
            <p className="flex items-center gap-2 text-sm text-ink">
              <span className="inline-block h-3 w-3 animate-spin rounded-full border-2 border-fog-300 border-t-transparent" />
              {queuedText(queued)}
            </p>
            <Button size="sm" onClick={() => void fog.cancel()} disabled={fog.cancelling}>
              {fog.cancelling ? "Cancelling…" : "Cancel"}
            </Button>
          </div>
        )}
        {queued?.lastError && !updating && (
          <p className="text-sm text-warn">The last attempt failed and will be retried: {queued.lastError}</p>
        )}
        {fog.gaveUp && !queued && (
          <p className="text-sm text-warn">The queued update couldn't be installed: {fog.gaveUp}</p>
        )}
        {updating && (
          <p className="flex items-center gap-2 text-sm text-warn">
            <span className="inline-block h-3 w-3 animate-spin rounded-full border-2 border-warn/30 border-t-transparent" />
            Updating — fogd is restarting…
          </p>
        )}
        {restart.timedOut && (
          <p className="text-sm text-warn">
            The server hasn't come back on a new version. The update may still be finishing — or it
            failed; check again in a minute.
          </p>
        )}
        {fog.error && !updating && <p className="text-sm text-warn">{fog.error}</p>}
        <div className="space-y-2 border-t border-veil-edge pt-4">
          <Toggle
            checked={setAuto.isPending ? !!setAuto.variables : auto}
            onChange={(on) => setAuto.mutate(on)}
            disabled={!settings.data || setAuto.isPending}
            label="Install fog updates automatically"
          />
          <p className="text-sm text-ink-muted">
            Fog checks for a new release every half hour. With this on, it installs one as soon as no app is deploying
            or updating, then restarts; a release that doesn't come back healthy is put back and not tried again.
          </p>
          {setAuto.isError && <p className="text-sm text-warn">{errorText(setAuto.error, "The setting couldn't be saved.")}</p>}
        </div>
        {updating && <p className="text-xs text-ink-muted">This page reloads automatically when the new version is up.</p>}
      </div>
      {settingsOpen && (
        <UpdateSourceModal onClose={() => setSettingsOpen(false)} onSaved={() => void check.refetch()} />
      )}
    </Section>
  );
}

// The source fog checks: which repository, and the token for a private
// one. Both are set once and then left alone, so they sit behind the
// header's settings icon instead of taking the top of the section.
function UpdateSourceModal({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const qc = useQueryClient();
  const { value, set, loading } = useSettingsForm(["update_base_url"]);
  const secrets = useQuery({
    queryKey: secretsKey,
    queryFn: () => get<{ keys: string[] }>("/api/system/secrets"),
  });
  const secretsKnown = !!secrets.data;
  const hasToken = secrets.data?.keys.includes("update_basic_auth") ?? false;
  const [authToken, setAuthToken] = useState("");
  const err = useErrorLine();

  const save = useMutation({
    mutationFn: async () => {
      await put("/api/settings", { update_base_url: value("update_base_url").trim() });
      // An empty box means "keep the saved token", never "clear it".
      if (authToken.trim()) {
        await put("/api/system/secrets", { key: "update_basic_auth", value: authToken.trim() });
      }
    },
    onMutate: err.clear,
    onSuccess: async () => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: settingsQuery.queryKey }),
        qc.invalidateQueries({ queryKey: secretsKey }),
      ]);
      // The last answer was about the old source; ask the new one.
      onSaved();
      onClose();
    },
    onError: err.fail("Couldn't save the update source"),
  });

  return (
    <Modal title="Update source" onClose={onClose}>
      <div className="space-y-6">
        {loading ? (
          <Loading label="Loading update settings…" />
        ) : (
          <Field label="Repository URL" value={value("update_base_url")} onChange={set("update_base_url")}
            placeholder="http://gitea.lan/matthew/fog"
            hint="An http:// or https:// URL: a Gitea, Forgejo, GitHub or GitLab repo, a directory of release files, or a latest.json itself. Fog finds the latest signed release there. No spaces, quotes, ?, # or @." />
        )}
        {/* Whether a token is already saved is a fact about the server — the
            hint waits for the answer instead of guessing "none saved". */}
        <Field label="Access token (for private repos)" type="password" value={authToken}
          onChange={(e) => setAuthToken(e.target.value)}
          placeholder={!secretsKnown ? "checking for a saved token…" : hasToken ? "•••••• (saved — enter only to replace)" : "paste the token — nothing else"}
          hint={!secretsKnown
            ? "Checking whether a token is already saved…"
            : hasToken
              ? "A token is saved and will be used — leave this empty unless you want to replace it."
              : "A read-only access token, stored encrypted."} />
        <p className="text-xs text-ink-muted">
          A token is only ever sent to the source it was saved for, and only over https. Moving the source to
          another host deletes it — paste a token for the new host after saving.
        </p>
        <ErrorLine error={err.error} />
        <div className="flex items-center gap-3">
          {/* Disabled until the settings land: saving from an unloaded form
              would write a blank over the stored URL. */}
          <Button variant="primary" onClick={() => save.mutate()} disabled={save.isPending || loading}>
            {save.isPending ? "Saving…" : "Save"}
          </Button>
          <Button onClick={onClose} disabled={save.isPending}>Cancel</Button>
        </div>
      </div>
    </Modal>
  );
}
