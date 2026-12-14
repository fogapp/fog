// Patch, the public registry of recipes: an app's patches there to install,
// and a local patch to publish there. Installing lays a patch's reference
// diff onto the app's stack; when it doesn't apply to the version this box
// runs, the mechanic opens a case and re-makes it from the recipe, held to
// the recipe's envelope. Publishing sends a recipe fog drafts from the
// commit — the operator reads and edits it first — with the patch made on
// upstream's head.

import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { get, post, type AppDrift, type PatchCard, type PatchInstallResult, type PatchLink, type PatchPublishDraft, type PatchPublished } from "../../api";
import { ErrorLine, LoadError } from "../../components/Async";
import Button from "../../components/Button";
import { FilterInput, TextArea } from "../../components/Field";
import Modal from "../../components/Modal";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";

export const patchLinkQueryKey = ["maintenance-patch"];

export function usePatchLink() {
  return useQuery({ queryKey: patchLinkQueryKey, queryFn: () => get<PatchLink>("/api/maintenance/patch") });
}

const appUrl = (app: string) => `/api/maintenance/apps/${encodeURIComponent(app)}`;

// FromPatch lists an app's patches on Patch, to install one.
export function FromPatch({ app, onDrift }: { app: string; onDrift: (d: AppDrift) => void }) {
  const [q, setQ] = useState("");
  const link = usePatchLink();
  const list = useQuery({
    queryKey: ["maintenance-patch-listings", app, q],
    queryFn: () => get<PatchCard[]>(`${appUrl(app)}/patch/listings${q ? `?q=${encodeURIComponent(q)}` : ""}`),
  });
  const err = useErrorLine();
  const [done, setDone] = useState<PatchInstallResult | null>(null);
  const install = useMutation({
    mutationFn: (id: string) => post<PatchInstallResult>(`${appUrl(app)}/patch/install`, { id }),
    onMutate: () => { err.clear(); setDone(null); },
    onSuccess: (out) => { setDone(out); onDrift(out.drift); },
    onError: err.fail("Couldn't install it"),
  });
  const origin = link.data?.url ?? "https://patch.fog.app";
  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2">
        <div className="flex-1">
          <FilterInput label={`Search ${app}'s patches on Patch`} placeholder="Search Patch…" value={q} onChange={setQ} />
        </div>
        <a className="text-xs text-accent hover:underline" href={`${origin}/apps/${encodeURIComponent(app)}`} target="_blank" rel="noreferrer">
          Open on Patch ↗
        </a>
      </div>
      {list.isError && <p className="text-xs text-warn">Patch couldn't be reached.</p>}
      {list.data && list.data.length === 0 && <p className="text-xs text-ink-muted">No patches for {app} on Patch{q ? " match" : " yet"}.</p>}
      <ul className="divide-y divide-hair">
        {(list.data ?? []).slice(0, 20).map((c) => (
          <li key={c.id} className="flex items-start gap-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <a className="font-medium text-ink hover:text-accent" href={`${origin}/p/${c.id}`} target="_blank" rel="noreferrer">{c.title}</a>
              <p className="truncate text-xs text-ink-muted">
                {c.kind} · {c.installs} install{c.installs === 1 ? "" : "s"}
                {c.author && <> · @{c.author.handle}</>}
                {c.status && <> · checks {c.status}</>}
              </p>
            </div>
            <Button size="sm" disabled={install.isPending} onClick={() => install.mutate(c.id)}
              title="Lay it onto this app's patches; if it doesn't apply to this version, the mechanic fits it from its recipe">
              {install.isPending && install.variables === c.id ? "Installing…" : "Install"}
            </Button>
          </li>
        ))}
      </ul>
      {done?.install.applied && (
        <p className="text-xs text-ok">
          Added to {app}'s local patches ({done.install.method === "clean" ? "applied cleanly" : "applied with a three-way merge"}). Deploy {app} to run it.
        </p>
      )}
      {done && !done.install.applied && done.install.case ? (
        <p className="text-xs text-accent">
          It doesn't apply to this version as it is, so the mechanic is fitting it from its recipe:{" "}
          <Link className="underline" to={`${paths.maintenance}?case=${done.install.case}`}>case {done.install.case}</Link>.
        </p>
      ) : null}
      <ErrorLine error={err.error} />
    </div>
  );
}

// PublishToPatch is the dialog that sends one local patch to Patch.
export function PublishToPatch({ app, sha, onClose, onDrift }: { app: string; sha: string; onClose: () => void; onDrift: (d: AppDrift) => void }) {
  const link = usePatchLink();
  const draft = useQuery({ queryKey: ["maintenance-patch-draft", app, sha], queryFn: () => get<PatchPublishDraft>(`${appUrl(app)}/patches/${sha}/publish`) });
  const [recipe, setRecipe] = useState<string | null>(null);
  const [diff, setDiff] = useState(false);
  const err = useErrorLine();
  const publish = useMutation({
    mutationFn: () => post<{ published: PatchPublished; drift: AppDrift }>(`${appUrl(app)}/patches/${sha}/publish`, { recipe: recipe ?? draft.data?.recipe }),
    onMutate: err.clear,
    onSuccess: (out) => onDrift(out.drift),
    onError: err.fail("Patch didn't take it"),
  });
  const published = publish.data?.published;
  return (
    <Modal title="Publish to Patch" width="max-w-2xl" onClose={onClose}>
      {!link.data?.enrolled ? (
        <p className="text-sm text-ink-muted">
          Connect this fog to Patch first, in <Link className="text-accent" to={paths.settings("server/maintenance", "patch")}>Settings › Maintenance</Link>: what it publishes is signed by this fog, on your Patch account.
        </p>
      ) : published ? (
        <div className="space-y-2 text-sm">
          <p className="text-ok">Published as revision {published.revision}. Patch is checking it now: it builds, runs the app's tests and scans it.</p>
          <a className="text-accent hover:underline" href={published.url} target="_blank" rel="noreferrer">Open it on Patch ↗</a>
          {published.findings.length > 0 && (
            <ul className="list-disc pl-5 text-xs text-warn">
              {published.findings.map((f, i) => <li key={i}>{f.message}{f.path ? ` (${f.path})` : ""}</li>)}
            </ul>
          )}
          <div><Button onClick={onClose}>Done</Button></div>
        </div>
      ) : (
        <div className="space-y-3 text-sm">
          <p className="text-ink-muted">
            The recipe is what another fog's mechanic reads to make the same change on whatever version it runs. Fog drafted it from the commit:
            make the intent say what changes and why, and keep the envelope's paths as tight as the change.
          </p>
          {draft.isError && <LoadError label="Couldn't draft the recipe." error={draft.error} onRetry={() => draft.refetch()} />}
          {draft.data && (
            <>
              <TextArea label="recipe.yml" rows={16} spellCheck={false}
                value={recipe ?? draft.data.recipe} onChange={(e) => setRecipe(e.target.value)} />
              <button className="text-xs text-accent hover:underline" onClick={() => setDiff(!diff)}>
                {diff ? "Hide" : "Show"} the reference diff ({draft.data.files.length} file{draft.data.files.length === 1 ? "" : "s"}, made on upstream {draft.data.base.slice(0, 12)})
              </button>
              {diff && <pre className="max-h-72 overflow-auto rounded-md bg-fog-950 p-3 font-mono text-[11px] leading-snug text-ink">{draft.data.diff}</pre>}
              <p className="text-xs text-ink-muted">Everything published on Patch is public. Nothing about this box beyond the change itself is sent.</p>
              <div className="flex gap-2">
                <Button variant="primary" disabled={publish.isPending} onClick={() => publish.mutate()}>{publish.isPending ? "Publishing…" : "Publish"}</Button>
                <Button onClick={onClose}>Cancel</Button>
              </div>
            </>
          )}
          <ErrorLine error={err.error} />
        </div>
      )}
    </Modal>
  );
}
