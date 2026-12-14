// Where an app's patches go upstream: the forge, the operator's fork there,
// and a token that may push to the fork and open pull requests. Fog guesses
// the forge and the upstream repository from the app's repo URL, and finds
// or makes the fork itself with the token on the first proposal; the token
// is the operator's to give, and until they have, "Propose upstream" opens
// this dialog rather than failing: what proposing does, and where on the
// forge to get the token. A fork can still be named by hand, for one that
// lives somewhere fog wouldn't look (an organization, another name).

import { useState, type ReactNode } from "react";
import { Check } from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put, type UpstreamContrib } from "../../api";
import { ErrorLine } from "../../components/Async";
import Button from "../../components/Button";
import Field, { Select } from "../../components/Field";
import Modal from "../../components/Modal";
import { useErrorLine } from "../../lib/useErrorLine";

const upstreamKey = (app: string) => ["maintenance-upstream", app];
const upstreamUrl = (app: string) => `/api/maintenance/apps/${encodeURIComponent(app)}/upstream`;

export function useUpstream(app: string) {
  return useQuery({ queryKey: upstreamKey(app), queryFn: () => get<UpstreamContrib>(upstreamUrl(app)) });
}

// What the server asks for before it will send a patch (Upstreamer.Propose).
const hasFork = (c: UpstreamContrib) => !c.guessed && !!c.fork && !!c.pushUrl;
export const canPropose = (c?: UpstreamContrib) => !!c && !c.guessed && c.tokenSet;

const FORGE_NAME = { github: "GitHub", gitea: "Gitea / Forgejo" } as const;

// The forge's website, from its API address: where the token page is.
function forgeWeb(c: Pick<UpstreamContrib, "forge" | "apiBase">): string {
  if (c.forge === "github" && /api\.github\.com/.test(c.apiBase)) return "https://github.com";
  return c.apiBase.replace(/\/api\/v\d+\/?$/, "").replace(/\/$/, "");
}

const Ext = ({ href, children }: { href: string; children: ReactNode }) => (
  <a href={href} target="_blank" rel="noreferrer" className="text-accent hover:underline">
    {children} ↗
  </a>
);

function Step({ n, done, title, children }: { n: number; done: boolean; title: string; children: ReactNode }) {
  return (
    <li className="flex gap-3">
      <span
        className={`mt-0.5 grid size-5 shrink-0 place-items-center rounded-full text-[11px] font-semibold ${
          done ? "bg-ok/15 text-ok" : "border border-edge text-ink-muted"
        }`}
      >
        {done ? <Check className="size-3" aria-label="Done" /> : n}
      </span>
      <div className="min-w-0 flex-1 space-y-1">
        <p className={`font-medium ${done ? "text-ink-muted" : "text-ink"}`}>{title}</p>
        <div className="space-y-1 text-ink-muted">{children}</div>
      </div>
    </li>
  );
}

// The dialog. With a patch it is the stop before proposing it: saving goes
// on to send the patch. Without one it is the app's upstream settings.
export function UpstreamSetup({ app, saved, patch, onClose, onSaved }: {
  app: string;
  saved: UpstreamContrib;
  // The subject of the patch waiting to be proposed.
  patch?: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const qc = useQueryClient();
  const [form, setForm] = useState<Partial<UpstreamContrib>>({});
  const [token, setToken] = useState("");
  const [advanced, setAdvanced] = useState(!saved.upstream);
  const err = useErrorLine();
  const c = { ...saved, ...form };
  const web = forgeWeb(c);
  const github = c.forge === "github";
  // The fork's clone URL follows from its name until the operator types one.
  // No fork named leaves both empty, and the fork to fog.
  const fork = (c.fork ?? "").trim();
  const pushUrl = form.pushUrl ?? (fork ? (fork === saved.fork && saved.pushUrl) || (web ? `${web}/${fork}.git` : "") : "");
  const save = useMutation({
    mutationFn: () =>
      put<UpstreamContrib>(upstreamUrl(app), {
        forge: c.forge, apiBase: c.apiBase, upstream: c.upstream, fork, pushUrl, user: c.user,
        ...(token ? { token } : {}),
      }),
    onMutate: err.clear,
    onSuccess: (next) => {
      qc.setQueryData(upstreamKey(app), next);
      onSaved();
    },
    onError: err.fail("Couldn't save"),
  });
  const set = (k: keyof UpstreamContrib) => (e: React.ChangeEvent<HTMLInputElement>) => setForm({ ...form, [k]: e.target.value });
  const tokenDone = saved.tokenSet;
  const ready = !!c.upstream && !!c.apiBase && (tokenDone || !!token.trim());
  const upstream = c.upstream || "the upstream repository";

  return (
    <Modal title={patch ? `Before ${app}'s patch can go upstream` : `Where ${app}'s patches go upstream`} onClose={onClose} width="max-w-xl">
      <form
        className="space-y-5 text-sm"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <div className="space-y-2 text-ink-muted">
          {patch && <p className="text-ink">“{patch}” hasn't been sent yet.</p>}
          <p>
            Proposing a patch opens a pull request on <span className="font-mono text-ink">{upstream}</span>. Fog replays the patch
            on its own onto upstream's newest commit, pushes it to a branch on <em>your fork</em> of the repository, and opens
            the pull request from that branch. Upstream merging it is all that's left: the next update drops the patch from
            your stack.
          </p>
          <p>
            Fog can't push to upstream itself, so it needs one thing from you, once for this app: an access token for your
            account on {FORGE_NAME[c.forge]}. {hasFork(saved)
              ? <>The branch goes to your fork <span className="font-mono text-ink">{saved.fork}</span>.</>
              : "With it fog forks the repository into your account the first time, or uses the fork you already have."}
          </p>
        </div>

        <ol className="space-y-4">
          <Step n={1} done={tokenDone} title="Create an access token for your account">
            {github ? (
              <p>
                <Ext href="https://github.com/settings/tokens/new?scopes=public_repo&description=Fog%20maintenance">Create a classic token</Ext>{" "}
                with the <span className="font-mono text-ink">public_repo</span> scope (<span className="font-mono text-ink">repo</span> if
                upstream is private). It lets fog make the fork, push the branch to it and open the pull request, and nothing
                fog does uses it for anything else.
              </p>
            ) : (
              <p>
                {web ? <Ext href={`${web}/user/settings/applications`}>Generate a token</Ext> : "Generate a token"} under Settings ›
                Applications, with read and write on <span className="font-mono text-ink">repository</span> and read on{" "}
                <span className="font-mono text-ink">user</span>. It lets fog make the fork (or find the one you have), push the
                branch to it and open the pull request.
              </p>
            )}
            <p>The token is kept in fog's vault and never shown again.</p>
            <div className="grid gap-3 pt-1 sm:grid-cols-2">
              <Field
                label={tokenDone ? "Token (set: type to replace)" : "Token"}
                type="password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                autoComplete="off"
                autoFocus={!tokenDone}
              />
              {!github && <Field label="Account the token belongs to" value={c.user ?? ""} onChange={set("user")} />}
            </div>
          </Step>

          <Step n={2} done={false} title={patch ? "Save, and fog sends the patch" : "Save"}>
            <p>
              {patch
                ? "The pull request's link then shows on the patch, and the patch reads “proposed”."
                : "Propose upstream on any of this app's patches then works."}
            </p>
          </Step>
        </ol>

        <div className="space-y-3 border-t border-hair pt-3">
          <button type="button" className="text-xs text-ink-muted hover:text-ink" aria-expanded={advanced} onClick={() => setAdvanced(!advanced)}>
            {advanced ? "Hide" : "Check"} what fog read from the app's repo URL ({FORGE_NAME[c.forge]}, {c.upstream || "upstream unknown"}), or
            name the fork yourself
          </button>
          {advanced && (
            <div className="grid gap-3 sm:grid-cols-2">
              <Field
                label="Fork to send from (owner/name)"
                hint="Empty: fog makes or finds one in your account."
                placeholder={`you/${c.upstream?.split("/")[1] ?? "repo"}`}
                value={c.fork ?? ""}
                onChange={set("fork")}
              />
              <Field label="Fork's https clone URL" value={pushUrl} onChange={set("pushUrl")} disabled={!fork} />
              <Select label="Forge" value={c.forge} onChange={(e) => setForm({ ...form, forge: e.target.value as UpstreamContrib["forge"] })}>
                <option value="github">GitHub</option>
                <option value="gitea">Gitea / Forgejo</option>
              </Select>
              <Field label="API address" value={c.apiBase ?? ""} onChange={set("apiBase")} />
              <Field label="Upstream (owner/name)" value={c.upstream ?? ""} onChange={set("upstream")} />
            </div>
          )}
        </div>

        <ErrorLine error={err.error} className="text-sm text-warn" />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" disabled={!ready || save.isPending}>
            {save.isPending ? "Saving…" : patch ? "Save and propose" : "Save"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

// One line on where the app's patches go, with the way into the dialog.
export function UpstreamLine({ app }: { app: string }) {
  const q = useUpstream(app);
  const [open, setOpen] = useState(false);
  if (!q.data) return null;
  const c = q.data;
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="flex-1">
        {canPropose(c) ? (
          <>
            Patches go to <span className="font-mono">{c.upstream}</span> on {FORGE_NAME[c.forge]},{" "}
            {hasFork(c) ? <>by way of your fork <span className="font-mono">{c.fork}</span>.</> : "by way of a fork fog makes in your account with the first one."}
          </>
        ) : (
          <>Proposing patches to <span className="font-mono">{c.upstream || "upstream"}</span> isn't set up: it needs an access token.</>
        )}
      </span>
      <Button size="sm" onClick={() => setOpen(true)}>{canPropose(c) ? "Change" : "Set up"}</Button>
      {open && <UpstreamSetup app={app} saved={c} onClose={() => setOpen(false)} onSaved={() => setOpen(false)} />}
    </div>
  );
}
