// "Manifest" at the top of an app's Config: bring an installed app up to
// date with its manifest — <name>.fog.yaml in its repository, or one pasted.
// Importing makes an app; nothing else ever read the manifest again, so a
// volume or an env var added to it later never reached the app. fogd lays
// the manifest over the current spec (apps.MergeManifest: what fog and the
// operator added since stays), this lists what that changes, and the save is
// the operator's own, of exactly that spec — not through the page's draft,
// which carries only the fields its editors know.
//
// It opens with where the app came from. fogd keeps the catalog entry or
// manifest an app was created from (GET …/origin), so this can say what the
// app started as, what has been changed here since, and what its source has
// changed since — the three things nobody could tell when Paperclip lost
// the start command its catalog entry gave it.

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { get, post, put, type AppOrigin, type ManifestChange, type ManifestMerge, type SpecChange } from "../api";
import Button from "./Button";
import { SectionHead } from "./Section";
import { controlArea } from "./Field";
import { useAction } from "../lib/useAction";

const WHAT: Record<ManifestChange["what"], string> = {
  added: "Added",
  changed: "Changed",
  kept: "Kept — not in the manifest",
  // Only an apply from outside removes (apps.ApplyManifest); this page's
  // merge never does.
  removed: "Removed",
};

const SINCE: Record<SpecChange["what"], string> = { added: "added", changed: "changed", removed: "removed" };

const day = (iso?: string) => (iso ? new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "");

// One list of differences: "env · TZ changed", a line each.
function Changes({ title, empty, rows }: { title: string; empty: string; rows: { section: string; item?: string; what: string }[] }) {
  return (
    <div>
      <p className="text-xs font-medium text-ink-muted">{title}</p>
      {rows.length === 0 ? (
        <p className="mt-1 text-xs text-ink-muted">{empty}</p>
      ) : (
        <ul className="mt-1 space-y-0.5">
          {rows.map((c, i) => (
            <li key={i} className="font-mono text-xs text-ink">
              {c.section}{c.item ? <> · {c.item}</> : null} <span className="text-ink-muted">{c.what}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

// Where the app came from and how far it and its source have each moved.
function Origin({ origin }: { origin: AppOrigin }) {
  const up = origin.upstream;
  const recorded = origin.kind !== "";
  if (!recorded && !up) return null;
  return (
    <div className="space-y-3 rounded-lg border border-hair p-4">
      <p className="text-ink">
        {origin.kind === "catalog" && <>Installed from <span className="font-mono text-[13px]">{origin.catalog} · {origin.entry}</span> on {day(origin.installedAt)}.</>}
        {origin.kind === "manifest" && <>Imported from a manifest on {day(origin.installedAt)}.</>}
        {!recorded && up && (
          <>
            fog has no record of what this app was made from{up.guessed ? <>; it matches <span className="font-mono text-[13px]">{up.label}</span> by name</> : null}.
            What was changed here can't be told apart from what its source changed.
          </>
        )}
      </p>
      {recorded && (
        <Changes title="Changed here since" empty="Nothing: it is as it was installed."
          rows={(origin.edits ?? []).map((c) => ({ ...c, what: SINCE[c.what] }))} />
      )}
      {recorded && up && (
        <Changes title={up.from === "catalog" ? "Changed in the catalog since" : "Changed in the repository's manifest since"}
          empty="Nothing." rows={(up.since ?? []).map((c) => ({ ...c, what: SINCE[c.what] }))} />
      )}
      {up && (
        <Changes title={`What ${up.from === "catalog" ? "the catalog" : "the manifest"} asks for that this app doesn't have`}
          empty="Nothing: it is up to date." rows={up.behind.map((c) => ({ ...c, what: c.what }))} />
      )}
    </div>
  );
}

export function ManifestUpdate({ name, isGit, dirty, rev, onSaved }: {
  name: string; isGit: boolean;
  // The app's latest revision: any save changes what differs from its origin.
  rev: number;
  // Unsaved edits elsewhere on the page: a save here would discard them.
  dirty: boolean;
  onSaved: (message: string) => Promise<unknown>;
}) {
  const file = `${name}.fog.yaml`;
  const [pasting, setPasting] = useState(!isGit);
  const [yaml, setYaml] = useState("");
  const [merge, setMerge] = useState<ManifestMerge | null>(null);
  const { run, busy, error, setError } = useAction();
  const qc = useQueryClient();
  const origin = useQuery({ queryKey: ["app-origin", name, rev], queryFn: () => get<AppOrigin>(`/api/apps/${name}/origin`) });
  // The catalog entry is read by fogd, the way the repository's manifest is.
  const fromCatalog = !isGit && origin.data?.upstream?.from === "catalog";

  const compare = (body: { yaml?: string }) =>
    run(async () => {
      setMerge(await post<ManifestMerge>(`/api/apps/${name}/manifest`, body));
    }, "Couldn't read the manifest");

  const save = (deploy: boolean) =>
    run(async () => {
      if (!merge) return;
      const comment = merge.from === "pasted" ? "Brought up to date with a pasted manifest" : `Brought up to date with ${merge.file}`;
      await put(`/api/apps/${name}`, { spec: merge.spec, secrets: {}, comment, deploy });
      setMerge(null);
      setYaml("");
      await qc.invalidateQueries({ queryKey: ["app-origin", name] });
      await onSaved(deploy ? "Saved — deploy started, see Overview for progress" : "Saved");
    }, "Save failed");

  const discard = () => { setMerge(null); setError(""); };

  const readFile = async (f: File | undefined) => {
    if (f) setYaml(await f.text());
  };

  const groups = (["added", "changed", "kept"] as const)
    .map((what) => ({ what, rows: merge?.changes.filter((c) => c.what === what) ?? [] }))
    .filter((g) => g.rows.length > 0);
  const updates = groups.some((g) => g.what !== "kept");
  const newSecrets = merge?.changes.filter((c) => c.section === "secrets" && c.what === "added").map((c) => c.item) ?? [];

  return (
    <section id="manifest">
      <SectionHead title="Manifest" />
      <div className="mt-3 space-y-3 text-sm">
        <p className="text-ink-muted">
          Bring this app up to date with its manifest{isGit ? <> — <span className="font-mono text-[13px] text-ink">{file}</span> in its repository</> : fromCatalog ? " — its entry in the catalog" : null}.
          What the manifest says is laid over what's set here; secrets, where volumes live, hostnames and everything
          else fog added since stay. Nothing is saved until you say so.
        </p>

        {origin.data && <Origin origin={origin.data} />}

        {!merge && (
          <div className="flex flex-wrap items-center gap-2">
            {(isGit || fromCatalog) && (
              <Button size="sm" disabled={busy} onClick={() => compare({})}>
                {busy ? "Reading…" : isGit ? "Read from repository" : "Read from catalog"}
              </Button>
            )}
            {isGit && !pasting && (
              <Button size="sm" variant="ghost" onClick={() => setPasting(true)}>Paste a manifest instead</Button>
            )}
          </div>
        )}

        {!merge && pasting && (
          <div className="space-y-2">
            <textarea className={`${controlArea} h-40 w-full font-mono text-xs`} value={yaml}
              placeholder={`name: ${name}\nspec:\n  …`} onChange={(e) => setYaml(e.target.value)} />
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" disabled={busy || !yaml.trim()} onClick={() => compare({ yaml })}>
                {busy ? "Reading…" : "Compare"}
              </Button>
              <label className="cursor-pointer text-xs text-ink-muted underline decoration-dotted underline-offset-2 hover:text-ink">
                or choose a file
                <input type="file" accept=".yaml,.yml" className="sr-only" onChange={(e) => readFile(e.target.files?.[0])} />
              </label>
            </div>
          </div>
        )}

        {error && <p className="text-warn">{error}</p>}

        {merge && (
          <div className="space-y-3 rounded-lg border border-veil-edge bg-veil p-4">
            <p className="text-ink">
              {merge.from === "repository"
                ? <>From <span className="font-mono text-[13px]">{merge.file}</span>, as fog last checked the repository out.</>
                : merge.from === "catalog"
                  ? <>From <span className="font-mono text-[13px]">{merge.file}</span>, as the catalog has it now.</>
                  : "From the manifest you pasted."}
              {!updates && " This app is already up to date with it."}
            </p>
            {groups.map((g) => (
              <div key={g.what}>
                <p className="text-xs font-medium text-ink-muted">{WHAT[g.what]}</p>
                <ul className="mt-1 space-y-0.5">
                  {g.rows.map((c, i) => (
                    <li key={i} className="font-mono text-xs text-ink">
                      {c.section}{c.item ? <> · {c.item}</> : null}
                    </li>
                  ))}
                </ul>
              </div>
            ))}
            {newSecrets.length > 0 && (
              <p className="text-xs text-ink-muted">
                New secrets have no value yet ({newSecrets.join(", ")}): set them under Secrets once this is saved.
              </p>
            )}
            {merge.problem && <p className="text-sm text-warn">A save would be refused: {merge.problem}</p>}
            {dirty && updates && (
              <p className="text-xs text-warn">Saving this discards the unsaved changes below. Save or cancel those first.</p>
            )}
            <div className="flex flex-wrap gap-2">
              <Button size="sm" onClick={discard} disabled={busy}>{updates ? "Discard" : "Close"}</Button>
              {updates && (
                <>
                  <Button size="sm" onClick={() => save(false)} disabled={busy || dirty || !!merge.problem}>
                    {busy ? "Saving…" : "Save only"}
                  </Button>
                  <Button size="sm" variant="primary" onClick={() => save(true)} disabled={busy || dirty || !!merge.problem}>
                    {busy ? "Saving…" : "Save & deploy"}
                  </Button>
                </>
              )}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}
