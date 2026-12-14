// Changes: how far each git app has moved from upstream, both ways. Incoming
// is what upstream has that the app doesn't run yet; local patches are what
// the app runs that upstream doesn't have, each with how far it has got
// upstream. An app with either gets a listing of its own; the rest, which
// run upstream as it is, share one short list at the foot.

import { useState, type ReactNode } from "react";
import { ChevronRight, Ellipsis, Puzzle } from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { del, get, post, put, type AppDrift, type DownstreamMod, type DownstreamPatch, type RestackResult, type UpstreamProposal } from "../../api";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import Field from "../../components/Field";
import InvestigateButton from "../../components/InvestigateButton";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";
import { driftQuery } from "../../queries";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/fog-ui/ui/dropdown-menu";
import { AppMark, isFog } from "./AppMark";
import { UpstreamLine, UpstreamSetup, canPropose, useUpstream } from "./Upstream";
import { FromPatch, PublishToPatch, usePatchLink } from "./Patch";

const short = (sha?: string) => (sha ? sha.slice(0, 12) : "—");
const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

const STATUS_TONE: Record<string, string> = {
  local: "border-hair text-ink-muted",
  proposed: "border-accent/30 text-accent",
  accepted: "border-ok/30 text-ok",
  declined: "border-warn/30 text-warn",
  "local-only": "border-hair text-ink-faint",
};

// An app has something to show when it differs from upstream either way,
// or when something about it wants the operator: a restack that stopped, a
// stack waiting on a deploy, a build of fog under way or failed.
const hasChanges = (d: AppDrift) =>
  d.incomingCount > 0 || d.patches.length > 0 || !!d.conflict || !!d.pending || !!d.build?.running || !!d.build?.error;

// Nearly every app follows main; the branch is worth a word only when it isn't.
const oddBranch = (d: AppDrift) => (d.branch && d.branch !== "main" && d.branch !== "master" ? d.branch : "");

export default function Drift() {
  const qc = useQueryClient();
  const q = useQuery(driftQuery);
  const err = useErrorLine();
  // Fetching is one call per app; the quiet apps are folded away, so this
  // is how an operator finds out one of them has something new.
  const fetchAll = useMutation({
    mutationFn: async (apps: string[]) => {
      const results = await Promise.allSettled(apps.map((a) => post<AppDrift>(`/api/maintenance/apps/${encodeURIComponent(a)}/refresh`, {})));
      await qc.invalidateQueries({ queryKey: driftQuery.queryKey });
      const failed = results.filter((r) => r.status === "rejected").length;
      if (failed) throw new Error(`Upstream couldn't be fetched for ${failed} of ${plural(apps.length, "app")}.`);
    },
    onMutate: err.clear,
    onError: err.fail("Couldn't fetch upstream"),
  });
  if (q.isError) return <LoadError label="Couldn't read the apps' drift." error={q.error} onRetry={() => q.refetch()} />;
  if (!q.data) return <Loading label="Reading drift…" />;
  if (q.data.length === 0) {
    return <p className="text-sm text-ink-muted">No app is built from a git repository, so nothing here can drift from upstream.</p>;
  }
  const changed = q.data.filter(hasChanges);
  const quiet = q.data.filter((d) => !hasChanges(d));
  return (
    <div className="max-w-5xl space-y-8">
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 flex-1 text-sm text-ink-muted">
          {changed.length === 0
            ? `All ${plural(q.data.length, "app")} run upstream as it is, as last fetched.`
            : `${changed.length} of ${plural(q.data.length, "app")} ${changed.length === 1 ? "differs" : "differ"} from upstream.`}
        </p>
        <Button size="sm" disabled={fetchAll.isPending} onClick={() => fetchAll.mutate(q.data.map((d) => d.app))}>
          {fetchAll.isPending ? "Fetching…" : "Fetch upstream for all"}
        </Button>
        <ErrorLine error={err.error} className="w-full text-sm text-warn" />
      </div>
      {changed.map((d) => (
        <AppSection key={d.app} d={d} />
      ))}
      {quiet.length > 0 && (
        <section className="space-y-2">
          <h2 className="text-heading font-semibold text-ink">
            On upstream <span className="font-normal text-ink-muted">· {plural(quiet.length, "app")} with nothing incoming and no patches</span>
          </h2>
          <ul className="divide-y divide-hair border-y border-hair">
            {quiet.map((d) => (
              <QuietRow key={d.app} d={d} />
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

// What an app's listing does to it, whichever shape the listing takes.
function useAppActions(d: AppDrift) {
  const qc = useQueryClient();
  const err = useErrorLine();
  const setDrift = (next: AppDrift) =>
    qc.setQueryData<AppDrift[]>(driftQuery.queryKey, (all) => all?.map((x) => (x.app === next.app ? next : x)));
  const refresh = useMutation({
    mutationFn: () => post<AppDrift>(`/api/maintenance/apps/${encodeURIComponent(d.app)}/refresh`, {}),
    onMutate: err.clear,
    onSuccess: setDrift,
    onError: err.fail("Couldn't fetch upstream"),
  });
  const deploy = useMutation({
    mutationFn: () => post(`/api/apps/${encodeURIComponent(d.app)}/actions`, { action: "deploy" }),
    onMutate: err.clear,
    onError: err.fail("Couldn't start the deploy"),
  });
  return { err, setDrift, refresh, deploy };
}

function AppTitle({ app }: { app: string }) {
  if (isFog(app)) return <>fog <span className="font-normal text-ink-muted">(this server)</span></>;
  return <Link to={paths.app(app)} className="hover:text-accent">{app}</Link>;
}

// An app that differs from upstream: a card of its own, its name and what
// is different on the band across the top, then one block per kind of
// difference, each under its own heading.
function AppSection({ d }: { d: AppDrift }) {
  const { err, setDrift, refresh, deploy } = useAppActions(d);
  const branch = oddBranch(d);
  return (
    <section aria-label={d.app} className="overflow-hidden rounded-xl border border-hair">
      <header className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-hair bg-veil px-4 py-3">
        <AppMark app={d.app} size={36} />
        <div className="min-w-0 flex-1">
          <h2 className="truncate text-base font-semibold text-ink"><AppTitle app={d.app} /></h2>
          <p className="flex flex-wrap items-center gap-x-3 text-xs">
            {d.incomingCount > 0 && <span className="text-accent">↓ {d.incomingCount} incoming</span>}
            {d.patches.length > 0 && <span className="text-ink">↑ {plural(d.patches.length, "local patch", "local patches")}</span>}
            {d.pending && <span className="text-warn">not deployed yet</span>}
            {d.detached && <span className="text-warn">detached</span>}
            {branch && <span className="text-ink-muted">branch <span className="font-mono">{branch}</span></span>}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {d.pending && !isFog(d.app) && (
            <Button size="sm" variant="primary" disabled={deploy.isPending} onClick={() => deploy.mutate()}>
              {deploy.isPending ? "Deploying…" : "Deploy patches"}
            </Button>
          )}
          {isFog(d.app) && <FogBuild d={d} onDrift={setDrift} />}
          <Button size="sm" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
            {refresh.isPending ? "Fetching…" : "Fetch upstream"}
          </Button>
        </div>
      </header>
      <div className="divide-y divide-hair">
        {(d.conflict || d.note || err.error) && (
          <div className="space-y-2 px-4 py-3">
            {d.conflict && (
              <>
                <ConflictNote c={d.conflict} />
                <InvestigateButton source={`restack:${d.app}:${d.conflict.onto}`} app={d.app} kind="port" />
              </>
            )}
            {d.note && <p className="text-xs text-ink-muted">{d.note}</p>}
            <ErrorLine error={err.error} className="text-sm text-warn" />
          </div>
        )}
        <AppBody d={d} onDrift={setDrift} />
      </div>
    </section>
  );
}

// An app that runs upstream as it is: one line. It opens to the same blocks
// a changed app shows, for adding a first patch or changing its settings.
function QuietRow({ d }: { d: AppDrift }) {
  const { err, setDrift, refresh } = useAppActions(d);
  const [open, setOpen] = useState(false);
  const branch = oddBranch(d);
  return (
    <li>
      <div className="flex flex-wrap items-center gap-3 py-2">
        <button className="flex min-w-0 flex-1 items-center gap-2.5 text-left text-sm" onClick={() => setOpen(!open)} aria-expanded={open}>
          <ChevronRight className={`size-3.5 shrink-0 text-ink-muted transition-transform ${open ? "rotate-90" : ""}`} aria-hidden />
          <AppMark app={d.app} size={24} />
          <span className="truncate font-medium text-ink">{isFog(d.app) ? "fog (this server)" : d.app}</span>
          <span className="truncate text-xs text-ink-muted">
            {d.detached && "detached · "}
            {branch && <>branch <span className="font-mono">{branch}</span> · </>}
            <span className="font-mono">{short(d.base)}</span>
          </span>
        </button>
        {isFog(d.app) && <FogBuild d={d} onDrift={setDrift} />}
        <Button size="sm" variant="ghost" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
          {refresh.isPending ? "Fetching…" : "Fetch upstream"}
        </Button>
      </div>
      {(d.note || err.error) && (
        <div className="pb-2 pl-6">
          {d.note && <p className="text-xs text-ink-muted">{d.note}</p>}
          <ErrorLine error={err.error} className="text-sm text-warn" />
        </div>
      )}
      {open && (
        <div className="mb-3 ml-6 divide-y divide-hair rounded-lg border border-hair">
          <AppBody d={d} onDrift={setDrift} />
        </div>
      )}
    </li>
  );
}

// A block of an app's listing: a small heading with its count and its one
// action, and what it lists underneath.
function Block({ title, count, action, children }: { title: string; count?: number; action?: ReactNode; children: ReactNode }) {
  return (
    <div className="px-4 py-4">
      <div className="mb-2 flex min-h-6 items-center gap-2">
        <h3 className="text-xs font-semibold tracking-wide text-ink-muted uppercase">
          {title}
          {count !== undefined && count > 0 && <span className="ml-1.5 font-normal tabular-nums">{count}</span>}
        </h3>
        {action && <div className="ml-auto">{action}</div>}
      </div>
      {children}
    </div>
  );
}

function AppBody({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [settings, setSettings] = useState(false);
  return (
    <>
      {d.patches.length > 0 && d.incomingCount > 0 && (
        <div className="px-4 py-3">
          <RestackPanel d={d} onDrift={onDrift} />
        </div>
      )}
      <Patches d={d} onDrift={onDrift} />
      {d.incomingCount > 0 && <Incoming d={d} />}
      {!isFog(d.app) && <PatchBrowse d={d} onDrift={onDrift} />}
      <div className="px-4 py-2.5 text-xs text-ink-muted">
        <button className="flex w-full items-center gap-1.5 text-left hover:text-ink" onClick={() => setSettings(!settings)} aria-expanded={settings}>
          <ChevronRight className={`size-3.5 shrink-0 transition-transform ${settings ? "rotate-90" : ""}`} aria-hidden />
          <span className="font-medium">Upstream and updates</span>
          <span className="truncate">
            · running upstream <span className="font-mono">{short(d.base)}</span> · {d.detached ? "detached" : "following upstream"} · updates {d.policy || "manual"}
          </span>
        </button>
        {settings && (
          <div className="mt-3 space-y-3 pb-1 pl-5">
            <UpstreamLine app={d.app} />
            <Detach d={d} onDrift={onDrift} />
            <p>
              Updates for this app: <Link className="text-accent" to={paths.app(d.app, "updates")}>{d.policy || "manual"}</Link>
            </p>
            {d.extensions && (
              <p>
                Extension seam: <span className="font-mono">{d.extensions.dir}</span>
                {d.extensions.about && <> ({d.extensions.about})</>}. Changes there never conflict with upstream.
              </p>
            )}
          </div>
        )}
      </div>
    </>
  );
}

// PatchBrowse folds away an app's patches on Patch, to install one.
function PatchBrowse({ d, onDrift }: { d: AppDrift; onDrift: (d: AppDrift) => void }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="px-4 py-2.5 text-xs text-ink-muted">
      <button className="flex w-full items-center gap-1.5 text-left hover:text-ink" onClick={() => setOpen(!open)} aria-expanded={open}>
        <ChevronRight className={`size-3.5 shrink-0 transition-transform ${open ? "rotate-90" : ""}`} aria-hidden />
        <span className="font-medium">From Patch</span>
        <span className="truncate">· fixes and features other people made for {d.app}</span>
      </button>
      {open && <div className="mt-3 pb-1 pl-5"><FromPatch app={d.app} onDrift={onDrift} /></div>}
    </div>
  );
}

// The stack, in order, as one list. A mod is a local patch too — or a few
// that make one named change — so its patches sit in the same list, under
// the mod's name and what it is for, rather than in a list of their own.
type PatchGroup = { mod?: DownstreamMod; name?: string; patches: DownstreamPatch[] };

function groupByMod(d: AppDrift): PatchGroup[] {
  const out: PatchGroup[] = [];
  for (const p of d.patches) {
    if (!p.mod) {
      out.push({ patches: [p] });
      continue;
    }
    const group = out.find((g) => g.name === p.mod);
    if (group) group.patches.push(p);
    else out.push({ name: p.mod, mod: d.mods.find((m) => m.name === p.mod), patches: [p] });
  }
  return out;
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
  const row = (p: DownstreamPatch) => (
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
  );
  return (
    <Block
      title="Local patches"
      count={d.patches.length}
      action={!adding && <Button size="sm" onClick={() => setAdding(true)}>Add a patch</Button>}
    >
      {adding && <AddPatch app={d.app} onDone={(next) => { if (next) onDrift(next); setAdding(false); }} />}
      {d.patches.length === 0 && !adding && <p className="text-sm text-ink-muted">None: this app runs upstream as it is.</p>}
      <ul className="divide-y divide-hair">
        {groupByMod(d).map((g) =>
          g.name ? (
            <li key={`mod:${g.name}`} className="py-2.5">
              <p className="flex flex-wrap items-center gap-x-2 text-sm">
                <Puzzle className="size-3.5 shrink-0 text-accent" aria-hidden />
                <span className="font-medium text-ink">{g.name}</span>
                <span className="text-xs text-ink-muted">mod · {plural(g.patches.length, "patch", "patches")}</span>
              </p>
              {g.mod?.intent && <p className="mt-0.5 text-xs text-ink-muted">{g.mod.intent}</p>}
              {g.mod?.tests && g.mod.tests.length > 0 && <p className="mt-0.5 font-mono text-[11px] text-ink-faint">tests: {g.mod.tests.join(", ")}</p>}
              <ul className="mt-1 ml-1.5 divide-y divide-hair border-l border-hair pl-4">{g.patches.map(row)}</ul>
            </li>
          ) : (
            row(g.patches[0]!)
          ),
        )}
      </ul>
      <ErrorLine error={err.error} />
      {dialog}
    </Block>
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
  const [setup, setSetup] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const patchLink = usePatchLink();
  const upstream = useUpstream(app);
  const err = useErrorLine();
  const propose = useMutation({
    mutationFn: () => post<{ proposal: UpstreamProposal; drift: AppDrift }>(`/api/maintenance/apps/${encodeURIComponent(app)}/patches/${p.sha}/propose`, {}),
    onMutate: err.clear,
    onSuccess: (out) => { onDrift(out.drift); },
    onError: err.fail("Couldn't send it upstream"),
    // The first proposal may have made the fork: show where patches go now.
    onSettled: () => { upstream.refetch(); },
  });
  const sendable = (p.status === "local" || p.status === "declined") && !p.extension;
  const setStatus = (v: string) => {
    if (v === "proposed" || v === "declined") {
      const more = window.prompt(v === "proposed" ? "Where was it proposed? (a URL)" : "Why did upstream decline it?");
      if (more) onStatus(`${v} ${more}`);
    } else onStatus(v);
  };
  return (
    <li className="py-2.5 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <button className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-ink hover:text-accent" onClick={() => setDiff(!diff)} aria-expanded={diff} title="Show the diff">
          <ChevronRight className={`size-3.5 shrink-0 text-ink-muted transition-transform ${diff ? "rotate-90" : ""}`} aria-hidden />
          <span className="truncate">{p.subject}</span>
        </button>
        {p.extension && (
          <span className="rounded-full border border-ok/30 px-1.5 text-[11px] text-ok" title="Only adds to the app's extension directory: no upstream release conflicts with it">
            extension · no drift
          </span>
        )}
        {p.patchId && (
          <a className="rounded-full border border-accent/30 px-1.5 text-[11px] text-accent hover:underline" href={`${patchLink.data?.url ?? "https://patch.fog.app"}/p/${p.patchId}`} target="_blank" rel="noreferrer" title="This patch is on Patch, the public registry">
            on Patch ↗
          </a>
        )}
        {p.status === "proposed" && p.detail?.startsWith("http") ? (
          <a className={`rounded-full border px-1.5 text-[11px] hover:underline ${STATUS_TONE.proposed}`} href={p.detail} target="_blank" rel="noreferrer">
            proposed · pull request ↗
          </a>
        ) : (
          <span className={`rounded-full border px-1.5 text-[11px] ${STATUS_TONE[p.status] ?? STATUS_TONE.local}`} title={p.detail}>
            {p.status}
          </span>
        )}
        {sendable && (
          <Button
            size="sm"
            disabled={busy || propose.isPending}
            // Without a token there is nothing to send it with:
            // say what's needed instead of letting the server refuse.
            onClick={() => (upstream.data && !canPropose(upstream.data) ? setSetup(true) : propose.mutate())}
            title="Push it to your fork (fog makes one if you have none) and open a pull request upstream"
          >
            {propose.isPending ? "Sending…" : "Propose upstream"}
          </Button>
        )}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button size="sm" variant="ghost" disabled={busy} aria-label={`More for “${p.subject}”`}>
              <Ellipsis aria-hidden />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-48">
            <DropdownMenuItem asChild>
              <a href={`/api/maintenance/apps/${encodeURIComponent(app)}/patches/${p.sha}/patch`}>Download .patch</a>
            </DropdownMenuItem>
            {!p.patchId && p.status !== "local-only" && !isFog(app) && (
              <DropdownMenuItem onSelect={() => setPublishing(true)}>Publish to Patch…</DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuLabel>Mark as</DropdownMenuLabel>
            {(["local", "proposed", "accepted", "declined", "local-only"] as const).map((v) => (
              <DropdownMenuItem key={v} disabled={v === p.status && v !== "proposed" && v !== "declined"} onSelect={() => setStatus(v)}>
                {v}{v === "proposed" || v === "declined" ? "…" : ""}
              </DropdownMenuItem>
            ))}
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={onDrop}>Drop the patch…</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      <p className="mt-0.5 pl-5 text-xs text-ink-muted">
        <span className="font-mono">{short(p.sha)}</span> · {p.author}
        {p.fixesError && <> · fixes {p.fixesError}</>}
        {p.case && <> · <Link className="hover:text-ink hover:underline" to={`/maintenance?case=${p.case}`}>case {p.case}</Link></>}
        {p.detail && !p.detail.startsWith("http") && <> · {p.detail}</>}
      </p>
      <ErrorLine error={err.error} className="mt-1 pl-5 text-xs text-warn" />
      {diff && <CommitDiff app={app} sha={p.sha} />}
      {publishing && <PublishToPatch app={app} sha={p.sha} onClose={() => setPublishing(false)} onDrift={onDrift} />}
      {setup && upstream.data && (
        <UpstreamSetup
          app={app}
          saved={upstream.data}
          patch={p.subject}
          onClose={() => setSetup(false)}
          onSaved={() => {
            setSetup(false);
            propose.mutate();
          }}
        />
      )}
    </li>
  );
}

// More than a screenful of upstream's commits says little the count doesn't;
// the first few show, and the rest on asking.
const INCOMING_SHOWN = 6;

function Incoming({ d }: { d: AppDrift }) {
  const [shown, setShown] = useState<string | null>(null);
  const [all, setAll] = useState(false);
  const list = all ? d.incoming : d.incoming.slice(0, INCOMING_SHOWN);
  const older = d.incomingCount - d.incoming.length;
  return (
    <Block title="Incoming from upstream" count={d.incomingCount}>
      <ul className="divide-y divide-hair text-sm">
        {list.map((c) => (
          <li key={c.sha} className="py-1.5">
            <button className="flex w-full items-center gap-1.5 text-left text-ink hover:text-accent" onClick={() => setShown(shown === c.sha ? null : c.sha)} aria-expanded={shown === c.sha}>
              <ChevronRight className={`size-3.5 shrink-0 text-ink-muted transition-transform ${shown === c.sha ? "rotate-90" : ""}`} aria-hidden />
              <span className="min-w-0 flex-1 truncate">{c.subject}</span>
              <span className="shrink-0 text-xs text-ink-muted">{c.author}</span>
              <span className="shrink-0 font-mono text-xs text-ink-muted">{short(c.sha)}</span>
            </button>
            {shown === c.sha && <CommitDiff app={d.app} sha={c.sha} />}
          </li>
        ))}
      </ul>
      {(d.incoming.length > INCOMING_SHOWN || older > 0) && (
        <p className="mt-2 text-xs text-ink-muted">
          {d.incoming.length > INCOMING_SHOWN && (
            <button className="text-accent hover:underline" onClick={() => setAll(!all)}>
              {all ? "Show fewer" : `Show all ${d.incoming.length}`}
            </button>
          )}
          {older > 0 && (all || d.incoming.length <= INCOMING_SHOWN) && <> …and {older} older.</>}
        </p>
      )}
    </Block>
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
      className="mb-3 space-y-3 rounded-md border border-veil-edge bg-veil p-3"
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
    <div className="space-y-2 rounded-md bg-accent/5 px-3 py-2">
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
    <div className="flex flex-wrap items-center gap-2">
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
        {d.detached ? "Follow upstream again" : "Detach"}
      </Button>
      <ErrorLine error={err.error} className="w-full text-sm text-warn" />
      {dialog}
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
