// Drift: how far each git app has moved from upstream, both ways. Incoming is
// what upstream has that the app doesn't run yet; patches are what the app
// runs that upstream doesn't have, each with how far it has got upstream.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { del, get, post, put, type AppDrift, type DownstreamPatch, type RestackResult, type UpstreamContrib, type UpstreamProposal } from "../../api";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import Field from "../../components/Field";
import InvestigateButton from "../../components/InvestigateButton";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";
import { driftQuery } from "../../queries";

const short = (sha?: string) => (sha ? sha.slice(0, 12) : "—");

const STATUS_TONE: Record<string, string> = {
  local: "border-hair text-ink-muted",
  proposed: "border-accent/30 text-accent",
  accepted: "border-ok/30 text-ok",
  declined: "border-warn/30 text-warn",
  "local-only": "border-hair text-ink-faint",
};

export default function Drift() {
  const q = useQuery(driftQuery);
  if (q.isError) return <LoadError label="Couldn't read the apps' drift." error={q.error} onRetry={() => q.refetch()} />;
  if (!q.data) return <Loading label="Reading drift…" />;
  if (q.data.length === 0) {
    return <p className="text-sm text-ink-muted">No app is built from a git repository, so nothing here can drift from upstream.</p>;
  }
  return (
    <div className="space-y-3">
      {q.data.map((d) => (
        <AppRow key={d.app} d={d} />
      ))}
    </div>
  );
}

function AppRow({ d }: { d: AppDrift }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const err = useErrorLine();
  const setDrift = (next: AppDrift) =>
    qc.setQueryData<AppDrift[]>(driftQuery.queryKey, (all) => all?.map((x) => (x.app === next.app ? next : x)));
  const refresh = useMutation({
    mutationFn: () => post<AppDrift>(`/api/maintenance/apps/${encodeURIComponent(d.app)}/refresh`, {}),
    onMutate: err.clear,
    onSuccess: (next) => {
      setDrift(next);
    },
    onError: err.fail("Couldn't fetch upstream"),
  });
  const deploy = useMutation({
    mutationFn: () => post(`/api/apps/${encodeURIComponent(d.app)}/actions`, { action: "deploy" }),
    onMutate: err.clear,
    onError: err.fail("Couldn't start the deploy"),
  });
  return (
    <div className="rounded-lg border border-hair p-4">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <button className="min-w-0 flex-1 text-left" onClick={() => setOpen(!open)} aria-expanded={open}>
          <span className="font-medium text-ink">{d.app === "fog" ? "fog (this server)" : d.app}</span>{" "}
          <span className="text-xs text-ink-muted">
            on {short(d.base)} · {d.branch}
          </span>
        </button>
        {d.detached && <span className="rounded-full border border-warn/30 px-1.5 text-[11px] text-warn">detached</span>}
        <span className={`text-xs ${d.incomingCount > 0 ? "text-accent" : "text-ink-muted"}`}>↓ {d.incomingCount} incoming</span>
        <span className={`text-xs ${d.patches.length > 0 ? "text-ink" : "text-ink-muted"}`}>
          ↑ {d.patches.length} patch{d.patches.length === 1 ? "" : "es"}
        </span>
        {d.pending && d.app !== "fog" && (
          <Button size="sm" variant="primary" disabled={deploy.isPending} onClick={() => deploy.mutate()}>
            {deploy.isPending ? "Deploying…" : "Deploy patches"}
          </Button>
        )}
        {d.app === "fog" && <FogBuild d={d} onDrift={setDrift} />}
        <Button size="sm" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
          {refresh.isPending ? "Fetching…" : "Fetch upstream"}
        </Button>
      </div>
      {d.conflict && (
        <div className="mt-2 space-y-2">
          <ConflictNote c={d.conflict} />
          <InvestigateButton source={`restack:${d.app}:${d.conflict.onto}`} app={d.app} kind="port" />
        </div>
      )}
      {d.note && <p className="mt-2 text-xs text-ink-muted">{d.note}</p>}
      <ErrorLine error={err.error} className="mt-2 text-sm text-warn" />
      {open && (
        <div className="mt-4 space-y-5">
          {d.patches.length > 0 && d.incomingCount > 0 && <RestackPanel d={d} onDrift={setDrift} />}
          {d.extensions && (
            <p className="text-xs text-ink-muted">
              Extension seam: <span className="font-mono">{d.extensions.dir}</span>
              {d.extensions.about && <> ({d.extensions.about})</>}. Changes there never conflict with upstream.
            </p>
          )}
          {d.mods.length > 0 && <Mods d={d} />}
          <Patches d={d} onDrift={setDrift} />
          <Incoming d={d} />
          <UpstreamSettings app={d.app} />
          <Detach d={d} onDrift={setDrift} />
          <p className="text-xs text-ink-muted">
            Updates for this app: <Link className="text-accent" to={paths.app(d.app, "updates")}>{d.policy || "manual"}</Link>
          </p>
        </div>
      )}
    </div>
  );
}

function Patches({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [adding, setAdding] = useState(false);
  const err = useErrorLine();
  const [ask, dialog] = useConfirm();
  const base = `/api/maintenance/apps/${encodeURIComponent(d.app)}/patches`;
  const drop = useMutation({
    mutationFn: (sha: string) => del<AppDrift>(`${base}/${sha}`),
    onMutate: err.clear,
    onSuccess: onDrift,
    onError: err.fail("Couldn't drop the patch"),
  });
  const status = useMutation({
    mutationFn: ({ sha, value }: { sha: string; value: string }) => put<AppDrift>(`${base}/${sha}/status`, { status: value }),
    onMutate: err.clear,
    onSuccess: onDrift,
    onError: err.fail("Couldn't change the patch's status"),
  });
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium text-ink">Local patches</h3>
        {!adding && <Button size="sm" onClick={() => setAdding(true)}>Add a patch</Button>}
      </div>
      {adding && <AddPatch app={d.app} onDone={(next) => { if (next) onDrift(next); setAdding(false); }} />}
      {d.patches.length === 0 && !adding && <p className="text-xs text-ink-muted">None — this app runs upstream as it is.</p>}
      {d.patches.map((p) => (
        <PatchRow
          key={p.sha}
          app={d.app}
          p={p}
          onDrift={onDrift}
          busy={drop.isPending || status.isPending}
          onStatus={(value) => status.mutate({ sha: p.sha, value })}
          onDrop={async () => {
            if (await ask({ title: `Drop “${p.subject}”?`, body: "The app keeps running it until the next deploy.", action: "Drop", danger: true })) {
              drop.mutate(p.sha);
            }
          }}
        />
      ))}
      <ErrorLine error={err.error} />
      {dialog}
    </div>
  );
}

function PatchRow({ app, p, busy, onStatus, onDrop, onDrift }: {
  app: string;
  p: DownstreamPatch;
  onDrift: (d: AppDrift) => void;
  busy: boolean;
  onStatus: (value: string) => void;
  onDrop: () => void;
}) {
  const [diff, setDiff] = useState(false);
  const err = useErrorLine();
  const propose = useMutation({
    mutationFn: () => post<{ proposal: UpstreamProposal; drift: AppDrift }>(`/api/maintenance/apps/${encodeURIComponent(app)}/patches/${p.sha}/propose`, {}),
    onMutate: err.clear,
    onSuccess: (out) => { onDrift(out.drift); },
    onError: err.fail("Couldn't send it upstream"),
  });
  const sendable = (p.status === "local" || p.status === "declined") && !p.extension;
  return (
    <div className="rounded-md border border-hair p-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <button className="min-w-0 flex-1 truncate text-left text-ink" onClick={() => setDiff(!diff)}>
          {p.subject}
        </button>
        {p.mod && <span className="rounded-full border border-accent/30 px-1.5 text-[11px] text-accent">mod · {p.mod}</span>}
        {p.extension && (
          <span className="rounded-full border border-ok/30 px-1.5 text-[11px] text-ok" title="Only adds to the app's extension directory: no upstream release conflicts with it">
            extension · no drift
          </span>
        )}
        <span className={`rounded-full border px-1.5 text-[11px] ${STATUS_TONE[p.status] ?? STATUS_TONE.local}`} title={p.detail}>
          {p.status}
        </span>
        <select
          className="rounded-md border border-hair bg-transparent px-1 text-xs text-ink-muted"
          value=""
          disabled={busy}
          onChange={(e) => {
            const v = e.target.value;
            if (v === "proposed" || v === "declined") {
              const more = window.prompt(v === "proposed" ? "Where was it proposed? (a URL)" : "Why did upstream decline it?");
              if (more) onStatus(`${v} ${more}`);
            } else if (v) onStatus(v);
          }}
          aria-label="Set upstream status"
        >
          <option value="">Set status…</option>
          <option value="local">local</option>
          <option value="proposed">proposed…</option>
          <option value="accepted">accepted</option>
          <option value="declined">declined…</option>
          <option value="local-only">local-only</option>
        </select>
        <a className="text-xs text-accent" href={`/api/maintenance/apps/${encodeURIComponent(app)}/patches/${p.sha}/patch`}>
          .patch
        </a>
        {sendable && (
          <Button size="sm" disabled={busy || propose.isPending} onClick={() => propose.mutate()} title="Push it to your fork and open a pull request upstream">
            {propose.isPending ? "Sending…" : "Propose upstream"}
          </Button>
        )}
        {p.status === "proposed" && p.detail?.startsWith("http") && (
          <a className="text-xs text-accent" href={p.detail} target="_blank" rel="noreferrer">pull request ↗</a>
        )}
        <Button size="sm" variant="danger" disabled={busy} onClick={onDrop}>Drop</Button>
      </div>
      <ErrorLine error={err.error} className="mt-1 text-xs text-warn" />
      <p className="mt-1 text-xs text-ink-muted">
        {short(p.sha)} · {p.author}
        {p.fixesError && <> · fixes {p.fixesError}</>}
        {p.case && <> · case {p.case}</>}
        {p.detail && <> · {p.detail}</>}
      </p>
      {diff && <CommitDiff app={app} sha={p.sha} />}
    </div>
  );
}

function Incoming({ d }: { d: AppDrift }) {
  const [shown, setShown] = useState<string | null>(null);
  return (
    <div className="space-y-2">
      <h3 className="text-sm font-medium text-ink">Incoming from upstream</h3>
      {d.incomingCount === 0 && <p className="text-xs text-ink-muted">Nothing — the app is on upstream's head as last fetched.</p>}
      <ul className="space-y-1 text-xs">
        {d.incoming.map((c) => (
          <li key={c.sha}>
            <button className="flex w-full gap-2 text-left text-ink-muted hover:text-ink" onClick={() => setShown(shown === c.sha ? null : c.sha)}>
              <span className="font-mono">{short(c.sha)}</span>
              <span className="min-w-0 flex-1 truncate text-ink">{c.subject}</span>
              <span>{c.author}</span>
            </button>
            {shown === c.sha && <CommitDiff app={d.app} sha={c.sha} />}
          </li>
        ))}
      </ul>
      {d.incomingCount > d.incoming.length && (
        <p className="text-xs text-ink-muted">…and {d.incomingCount - d.incoming.length} older.</p>
      )}
    </div>
  );
}

function CommitDiff({ app, sha }: { app: string; sha: string }) {
  const q = useQuery({
    queryKey: ["maintenance-commit", app, sha],
    queryFn: () => get<{ diff: string }>(`/api/maintenance/apps/${encodeURIComponent(app)}/commits/${sha}`),
    staleTime: Infinity,
  });
  if (q.isError) return <LoadError label="Couldn't read that commit." error={q.error} />;
  if (!q.data) return <Loading label="Reading the diff…" />;
  return <pre className="mt-2 max-h-96 overflow-auto rounded-md bg-fog-950 p-3 font-mono text-[11px] leading-snug text-ink">{q.data.diff}</pre>;
}

function AddPatch({ app, onDone }: { app: string; onDone: (d?: AppDrift) => void }) {
  const [patch, setPatch] = useState("");
  const [subject, setSubject] = useState("");
  const err = useErrorLine();
  const add = useMutation({
    mutationFn: () => post<AppDrift>(`/api/maintenance/apps/${encodeURIComponent(app)}/patches`, { patch, subject }),
    onMutate: err.clear,
    onSuccess: (d) => onDone(d),
    onError: err.fail("Couldn't add the patch"),
  });
  const mbox = patch.startsWith("From ");
  return (
    <form
      className="space-y-3 rounded-md border border-veil-edge bg-veil p-3"
      onSubmit={(e) => {
        e.preventDefault();
        add.mutate();
      }}
    >
      <label className="block text-xs text-ink-muted">
        Paste <span className="font-mono">git format-patch</span> output, or a plain diff
        <textarea
          className="mt-1 block h-40 w-full rounded-md border border-hair bg-fog-950 p-2 font-mono text-[11px] text-ink"
          value={patch}
          onChange={(e) => setPatch(e.target.value)}
          spellCheck={false}
        />
      </label>
      {!mbox && <Field label="Subject (for a plain diff)" value={subject} onChange={(e) => setSubject(e.target.value)} />}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" disabled={add.isPending || !patch.trim() || (!mbox && !subject.trim())}>
          {add.isPending ? "Applying…" : "Add to the stack"}
        </Button>
        <Button type="button" onClick={() => onDone()}>Cancel</Button>
      </div>
      <ErrorLine error={err.error} />
    </form>
  );
}

function ConflictNote({ c }: { c: RestackResult }) {
  return (
    <p className="rounded-md border border-warn/30 bg-warn/10 p-2 text-xs text-warn">
      The last update stopped: “{c.conflict?.subject}” doesn't apply to upstream {short(c.onto)}
      {c.conflict?.files.length ? <> (conflicts in {c.conflict.files.join(", ")})</> : null}. The app still runs what it ran. Drop or
      rework that patch, then update again.
    </p>
  );
}

// Restack: replay the patches onto upstream's head. The preview says what
// would happen — which patches carry over, which upstream already took,
// which one is in the way — before anything moves.
function RestackPanel({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [preview, setPreview] = useState<RestackResult | null>(null);
  const err = useErrorLine();
  const run = useMutation({
    mutationFn: (apply: boolean) =>
      post<{ result: RestackResult | null; drift: AppDrift }>(`/api/maintenance/apps/${encodeURIComponent(d.app)}/restack`, { apply }),
    onMutate: err.clear,
    onSuccess: (out, apply) => {
      onDrift(out.drift);
      setPreview(apply ? null : out.result);
    },
    onError: err.fail("Couldn't restack"),
  });
  return (
    <div className="space-y-2 rounded-md border border-hair p-3">
      <div className="flex flex-wrap items-center gap-2">
        <p className="flex-1 text-xs text-ink-muted">
          Upstream has moved on. Replaying the patches onto its head keeps them and brings in the {d.incomingCount} new commit
          {d.incomingCount === 1 ? "" : "s"}.
        </p>
        <Button size="sm" disabled={run.isPending} onClick={() => run.mutate(false)}>Preview restack</Button>
        {preview && !preview.conflict && (
          <Button size="sm" variant="primary" disabled={run.isPending} onClick={() => run.mutate(true)}>Restack</Button>
        )}
      </div>
      {preview && (
        <ul className="space-y-0.5 text-xs">
          {preview.kept.map((p) => <li key={p.sha} className="text-ink">✓ {p.subject}</li>)}
          {preview.upstreamed.map((p) => <li key={p.sha} className="text-ok">↑ {p.subject}: upstream has it, leaves the stack</li>)}
          {preview.conflict && <li className="text-warn">✗ {preview.conflict.subject}: conflicts in {preview.conflict.files.join(", ")}</li>}
        </ul>
      )}
      <ErrorLine error={err.error} />
    </div>
  );
}

function Mods({ d }: { d: AppDrift }) {
  return (
    <div className="space-y-2">
      <h3 className="text-sm font-medium text-ink">Mods</h3>
      {d.mods.map((m) => (
        <div key={m.name} className="rounded-md border border-accent/30 p-3 text-sm">
          <p className="text-ink">
            <span className="font-medium">{m.name}</span>{" "}
            <span className="text-xs text-ink-muted">· {m.patches} patch{m.patches === 1 ? "" : "es"}</span>
          </p>
          <p className="mt-1 text-xs text-ink-muted">{m.intent}</p>
          {m.tests && m.tests.length > 0 && <p className="mt-1 font-mono text-[11px] text-ink-faint">tests: {m.tests.join(", ")}</p>}
        </div>
      ))}
    </div>
  );
}

// Detaching: the honest end state for a change so large that following
// upstream no longer makes sense. Incoming commits stay visible, as
// suggestions to pull.
function Detach({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [ask, dialog] = useConfirm();
  const err = useErrorLine();
  const set = useMutation({
    mutationFn: (detached: boolean) => put<AppDrift>(`/api/maintenance/apps/${encodeURIComponent(d.app)}/detached`, { detached }),
    onMutate: err.clear,
    onSuccess: onDrift,
    onError: err.fail("Couldn't change that"),
  });
  return (
    <div className="flex flex-wrap items-center gap-2 border-t border-hair pt-3 text-xs text-ink-muted">
      <span className="flex-1">
        {d.detached
          ? "Detached: this app is yours now. Upstream's commits show here to pull from, and nothing updates or restacks it on its own."
          : "Following upstream: updates restack the local patches onto each new version."}
      </span>
      <Button
        size="sm"
        disabled={set.isPending}
        onClick={async () => {
          if (d.detached) return set.mutate(false);
          if (await ask({ title: `Detach ${d.app} from upstream?`, body: "Fog stops offering its updates. You can follow upstream again later.", action: "Detach" })) set.mutate(true);
        }}
      >
        {d.detached ? "Follow upstream again" : "Detach from upstream"}
      </Button>
      <ErrorLine error={err.error} className="w-full text-sm text-warn" />
      {dialog}
    </div>
  );
}

// Where this app's patches go upstream: the forge, the operator's fork, and
// a token that may push to it and open pull requests. Guessed from the repo
// URL until saved; the token goes in and never comes back.
function UpstreamSettings({ app }: { app: string }) {
  const qc = useQueryClient();
  const key = ["maintenance-upstream", app];
  const url = `/api/maintenance/apps/${encodeURIComponent(app)}/upstream`;
  const q = useQuery({ queryKey: key, queryFn: () => get<UpstreamContrib>(url) });
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<Partial<UpstreamContrib>>({});
  const [token, setToken] = useState("");
  const err = useErrorLine();
  const save = useMutation({
    mutationFn: () => put<UpstreamContrib>(url, { ...q.data, ...form, ...(token ? { token } : {}) }),
    onMutate: err.clear,
    onSuccess: (c) => { qc.setQueryData(key, c); setForm({}); setToken(""); setOpen(false); },
    onError: err.fail("Couldn't save"),
  });
  if (!q.data) return null;
  const c = { ...q.data, ...form };
  const set = (k: keyof UpstreamContrib) => (e: React.ChangeEvent<HTMLInputElement>) => setForm({ ...form, [k]: e.target.value });
  return (
    <div className="space-y-2 border-t border-hair pt-3 text-xs">
      <div className="flex items-center gap-2">
        <span className="flex-1 text-ink-muted">
          Upstream: {q.data.upstream || "unknown"} on {q.data.forge}
          {q.data.guessed ? " (not set up: patches can't be proposed yet)" : ` · fork ${q.data.fork}${q.data.tokenSet ? "" : " · no token"}`}
        </span>
        <Button size="sm" variant="ghost" onClick={() => setOpen(!open)}>{open ? "Cancel" : "Set up"}</Button>
      </div>
      {open && (
        <form className="grid gap-2 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <label className="text-ink-muted">Forge
            <select className="mt-1 block w-full rounded-md border border-hair bg-transparent p-1 text-ink" value={c.forge} onChange={(e) => setForm({ ...form, forge: e.target.value as UpstreamContrib["forge"] })}>
              <option value="github">GitHub</option>
              <option value="gitea">Gitea / Forgejo</option>
            </select>
          </label>
          <Field label="API address" value={c.apiBase ?? ""} onChange={set("apiBase")} />
          <Field label="Upstream (owner/name)" value={c.upstream ?? ""} onChange={set("upstream")} />
          <Field label="Your fork (owner/name)" value={c.fork ?? ""} onChange={set("fork")} />
          <Field label="Fork's https clone URL" value={c.pushUrl ?? ""} onChange={set("pushUrl")} />
          <Field label="Account (Gitea)" value={c.user ?? ""} onChange={set("user")} />
          <Field label={q.data.tokenSet ? "Token (set — type to replace)" : "Token"} type="password" value={token} onChange={(e) => setToken(e.target.value)} autoComplete="off" />
          <div className="flex items-end">
            <Button type="submit" size="sm" variant="primary" disabled={save.isPending}>Save</Button>
          </div>
          <ErrorLine error={err.error} className="text-sm text-warn sm:col-span-2" />
        </form>
      )}
    </div>
  );
}

// Fog's own patches don't deploy: they are built here into a new fogd,
// signed with this server's key, and installed with self-update's guard.
function FogBuild({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [ask, dialog] = useConfirm();
  const err = useErrorLine();
  const build = useMutation({
    mutationFn: (latest: boolean) => post<AppDrift>("/api/maintenance/fog/build", { latest }),
    onMutate: err.clear,
    onSuccess: (next) => { onDrift(next); },
    onError: err.fail("Couldn't start the build"),
  });
  const running = d.build?.running;
  if (d.patches.length === 0 && !d.build) return null;
  const go = async (latest: boolean) => {
    if (await ask({
      title: latest ? "Build fog on the newest release?" : "Build and install fog?",
      body: "Fog builds itself from its source with your patches (a few minutes, with network for its toolchains), installs it and restarts. If the new fogd doesn't come up, the previous one is put back.",
      action: "Build and install",
    })) build.mutate(latest);
  };
  return (
    <>
      {d.patches.length > 0 && !running && (
        <>
          {d.pending && <Button size="sm" variant="primary" disabled={build.isPending} onClick={() => go(false)}>Build and install</Button>}
          {d.incomingCount > 0 && <Button size="sm" disabled={build.isPending} onClick={() => go(true)}>Build on the new release</Button>}
        </>
      )}
      {running && <span className="text-xs text-accent">Building fog…</span>}
      {d.build && !running && d.build.error && <span className="text-xs text-warn" title={d.build.log}>Last build failed: {d.build.error}</span>}
      {err.error && <span className="text-xs text-warn">{err.error}</span>}
      {dialog}
    </>
  );
}
