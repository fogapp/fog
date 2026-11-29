// "Manifest" at the top of an app's Config: bring an installed app up to
// date with its manifest — <name>.fog.yaml in its repository, or one pasted.
// Importing makes an app; nothing else ever read the manifest again, so a
// volume or an env var added to it later never reached the app. fogd lays
// the manifest over the current spec (apps.MergeManifest: what fog and the
// operator added since stays), this lists what that changes, and the save is
// the operator's own, of exactly that spec — not through the page's draft,
// which carries only the fields its editors know.

import { useState } from "react";
import { post, put, type ManifestChange, type ManifestMerge } from "../api";
import Button from "./Button";
import { SectionHead } from "./Section";
import { controlArea } from "./Field";
import { useAction } from "../lib/useAction";

const WHAT: Record<ManifestChange["what"], string> = {
  added: "Added",
  changed: "Changed",
  kept: "Kept — not in the manifest",
};

export function ManifestUpdate({ name, isGit, dirty, onSaved }: {
  name: string; isGit: boolean;
  // Unsaved edits elsewhere on the page: a save here would discard them.
  dirty: boolean;
  onSaved: (message: string) => Promise<unknown>;
}) {
  const file = `${name}.fog.yaml`;
  const [pasting, setPasting] = useState(!isGit);
  const [yaml, setYaml] = useState("");
  const [merge, setMerge] = useState<ManifestMerge | null>(null);
  const { run, busy, error, setError } = useAction();

  const compare = (body: { yaml?: string }) =>
    run(async () => {
      setMerge(await post<ManifestMerge>(`/api/apps/${name}/manifest`, body));
    }, "Couldn't read the manifest");

  const save = (deploy: boolean) =>
    run(async () => {
      if (!merge) return;
      const comment = merge.from === "repository" ? `Brought up to date with ${merge.file}` : "Brought up to date with a pasted manifest";
      await put(`/api/apps/${name}`, { spec: merge.spec, secrets: {}, comment, deploy });
      setMerge(null);
      setYaml("");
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
          Bring this app up to date with its manifest{isGit ? <> — <span className="font-mono text-[13px] text-ink">{file}</span> in its repository</> : null}.
          What the manifest says is laid over what's set here; secrets, where volumes live, hostnames and everything
          else fog added since stay. Nothing is saved until you say so.
        </p>

        {!merge && (
          <div className="flex flex-wrap items-center gap-2">
            {isGit && (
              <Button size="sm" disabled={busy} onClick={() => compare({})}>
                {busy ? "Reading…" : "Read from repository"}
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
