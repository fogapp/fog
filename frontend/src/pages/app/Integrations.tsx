// The Integrations tab: the other apps on the server this app can connect
// to, one entry each, as its fog.yaml's wants name them
// (docs/integrations-contract.md). Connecting sets up everything this app
// needs from that one — credentials minted for it alone, access to the
// app — and redeploys it. What gets set where stays off this page.
// An app a person must approve sends the operator to its page, which sends
// them back here (?connected=, ?declined=, ?error=, or ?connecting= when
// setting it has to wait for a deploy of this app under way).
// Several can be ticked and connected together, with one redeploy after
// them all — all but those asking approval, which go one at a time.
//
// An app's own page can send the operator here to connect one app
// (?connect=<provider>&return_to=<its page>, the link GET
// /app/v1/integrations hands it). The tab then asks about that one alone,
// above the lists, and once the redeploy has finished sends them back
// where they came from.

import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, get, post } from "../../api";
import type { DeployStatusResponse, IntegrationEntry, IntegrationsList } from "../../api";
import { LoadError, Loading, errorText } from "../../components/Async";
import AppIcon from "../../components/AppIcon";
import Button, { buttonClass } from "../../components/Button";
import { timeAgo } from "../../lib/format";
import { paths } from "../../lib/paths";
import type { DeployWait } from "../../lib/useAppData";
import { catalogQuery } from "../../queries";
import { Group, Pill, Veil } from "./cockpit";

const integrationsKey = (name: string) => ["app", name, "integrations"];

// What an app's own page asked for: this app connected to provider, and
// the page to go back to. It is kept for the tab's session while the
// operator is away approving at the provider, which sends them back here
// without it.
interface Ask { provider: string; to: string }
const askKey = (name: string) => `fog.integrations.ask.${name}`;

function readAsk(name: string, params: URLSearchParams): Ask | null {
  const provider = params.get("connect");
  if (provider) return { provider, to: params.get("return_to") ?? "" };
  // Only on the way back from the provider; an ask abandoned there is over.
  if (!(params.has("connected") || params.has("declined") || params.has("error") || params.has("connecting"))) return null;
  // Read and left in place: React may run a state initializer twice. The
  // effect that reads how the approval went forgets it.
  try {
    const kept = sessionStorage.getItem(askKey(name));
    return kept ? JSON.parse(kept) as Ask : null;
  } catch { return null; /* no storage: the way back is lost, the connection isn't */ }
}

function forgetAsk(name: string) {
  try { sessionStorage.removeItem(askKey(name)); } catch { /* nothing kept */ }
}

// Where the asked connection stands once Connect has been pressed.
// "set" is connected with no redeploy to wait for: the app isn't running.
type Phase = "" | "deploying" | "set" | "done" | "failed" | "timeout";

export function IntegrationsTab({ name, onSaved, awaitDeploy }: {
  name: string;
  onSaved: () => void;
  awaitDeploy: () => Promise<DeployWait>;
}) {
  const qc = useQueryClient();
  const base = `/api/apps/${encodeURIComponent(name)}/integrations`;
  const q = useQuery({ queryKey: integrationsKey(name), queryFn: () => get<IntegrationsList>(base) });
  const catalog = useQuery(catalogQuery);
  const entryFor = (app: string) => catalog.data?.entries.find((e) => e.id === app);
  const titleOf = (app: string) => entryFor(app)?.title ?? app;
  // What just happened, said once above the lists; and the refusal that
  // stopped a disconnect, with the way past it.
  const [note, setNote] = useState("");
  const [error, setError] = useState<{ text: string; forceProvider?: string } | null>(null);

  const [params, setParams] = useSearchParams();
  const [ask, setAsk] = useState<Ask | null>(() => readAsk(name, params));
  const [phase, setPhase] = useState<Phase>("");
  // The way back, as fog accepts it: a page of one of the two apps.
  const backQuery = {
    queryKey: [...integrationsKey(name), "return", ask?.provider, ask?.to],
    queryFn: () => get<{ url: string; app: string }>(
      `${base}/${encodeURIComponent(ask!.provider)}/return?to=${encodeURIComponent(ask!.to)}`),
    retry: false,
    staleTime: Infinity,
  };
  const back = useQuery({ ...backQuery, enabled: !!ask?.to }).data;

  // The asked connection is set: wait out the redeploy, then go back. A
  // redeploy that failed, or an app that isn't running, keeps them here
  // with the way back as a button.
  const finish = async (deploying: boolean) => {
    if (!deploying) return setPhase("set");
    setPhase("deploying");
    const outcome = await awaitDeploy();
    if (outcome === "gone") return;
    if (outcome === "timeout") return setPhase("timeout");
    const st = await get<DeployStatusResponse>(`/api/apps/${encodeURIComponent(name)}/deploy-status`).catch(() => undefined);
    if (st?.last?.status !== "succeeded") return setPhase("failed");
    setPhase("done");
    const to = ask?.to ? await qc.ensureQueryData(backQuery).catch(() => undefined) : undefined;
    if (to) window.location.assign(to.url);
  };

  // Back from a provider's approval page: say how it went, once.
  useEffect(() => {
    const connected = params.get("connected"), declined = params.get("declined"), failed = params.get("error");
    const connecting = params.get("connecting");
    if (!connected && !declined && !failed && !connecting) return;
    forgetAsk(name);
    if (connecting) {
      setNote(`Approved in ${titleOf(connecting)}. ${name} is busy — a deploy of it is under way — so fog connects it as soon as that finishes, then redeploys it.`);
      void qc.invalidateQueries({ queryKey: integrationsKey(name) });
    }
    if (connected && connected === ask?.provider) void finish(params.get("deploying") === "1");
    else if (connected) setNote(`Connected to ${titleOf(connected)}. ${redeploySentence(name, params.get("deploying") === "1")}`);
    if (declined) setNote(`The request was declined in ${titleOf(declined)}, so nothing changed.`);
    if (failed) setError({ text: failed });
    setParams({}, { replace: true });
    onSaved();
    // titleOf only refines the wording; the params are what trigger this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [params, setParams, name, onSaved]);

  const settle = async (text: string) => {
    setNote(text);
    setError(null);
    onSaved();
    await qc.invalidateQueries({ queryKey: integrationsKey(name) });
  };

  const connect = useMutation({
    mutationFn: (e: IntegrationEntry) =>
      post<{ deploying?: boolean; consentUrl?: string }>(base, { provider: e.provider, deploy: true }),
    onSuccess: (r, e) => {
      // Approved at the provider, which sends the person back here.
      if (r.consentUrl) {
        if (ask?.provider === e.provider) {
          try { sessionStorage.setItem(askKey(name), JSON.stringify(ask)); } catch { /* they come back without it */ }
        }
        return window.location.assign(r.consentUrl);
      }
      if (ask?.provider === e.provider) {
        void finish(!!r.deploying);
        return settle("");
      }
      return settle(`Connected to ${titleOf(e.provider)}. ${redeploySentence(name, !!r.deploying)}`);
    },
    onError: (err) => { setNote(""); setError({ text: errorText(err, "Couldn't connect") }); },
  });
  const disconnect = useMutation({
    mutationFn: ({ e, force }: { e: IntegrationEntry; force: boolean }) =>
      del<{ deploying: boolean }>(`${base}/${encodeURIComponent(e.provider)}?deploy=1${force ? "&force=1" : ""}`),
    onSuccess: (r, { e }) => settle(e.state === "pending"
      ? `Cancelled the request to ${titleOf(e.provider)}.`
      : `Disconnected from ${titleOf(e.provider)}. ${redeploySentence(name, r.deploying)}`),
    onError: (err, { e }) => { setNote(""); setError({ text: errorText(err, "Couldn't disconnect"), forceProvider: e.provider }); },
  });
  // Ticked for connecting together. Only entries that can go in a batch:
  // connectable now, and not asking approval at the provider.
  const [picked, setPicked] = useState<string[]>([]);
  const connectMany = useMutation({
    mutationFn: (providers: string[]) =>
      post<{ deploying: boolean; results: { provider: string; error?: string }[] }>(base, { providers, deploy: true }),
    onSuccess: async (r) => {
      setPicked([]);
      const ok = r.results.filter((x) => !x.error).map((x) => titleOf(x.provider));
      const failed = r.results.filter((x) => x.error);
      await settle(ok.length ? `Connected to ${listOf(ok)}. ${redeploySentence(name, r.deploying)}` : "");
      if (failed.length) setError({ text: failed.map((x) => `${titleOf(x.provider)}: ${x.error}`).join(" · ") });
    },
    onError: (err) => { setNote(""); setError({ text: errorText(err, "Couldn't connect") }); },
  });
  const busy = connect.isPending || disconnect.isPending || connectMany.isPending;

  if (q.isLoading) return <Loading label="Loading integrations…" />;
  if (q.isError || !q.data) return <LoadError label="Couldn't load integrations" error={q.error} onRetry={() => q.refetch()} />;
  const { connected, available } = q.data;
  const appTitle = titleOf(name);
  const batchable = (e: IntegrationEntry) => (e.state === "available" || !!e.incomplete) && !e.consent && !e.problem;
  const pickable = [...connected, ...available].filter(batchable).map((e) => e.provider);
  const chosen = picked.filter((p) => pickable.includes(p));
  const toggle = (provider: string, on: boolean) =>
    setPicked((cur) => on ? [...cur.filter((p) => p !== provider), provider] : cur.filter((p) => p !== provider));

  const card = (e: IntegrationEntry) => {
    const entry = entryFor(e.provider);
    const title = titleOf(e.provider);
    const connecting = (connect.isPending && connect.variables?.provider === e.provider)
      || (connectMany.isPending && !!connectMany.variables?.includes(e.provider));
    // Connecting this one leaves fog for the provider's own page.
    const asks = !!e.consent && (e.state === "available" || !!e.incomplete);
    return (
      <Veil key={e.provider} className="px-5 py-4">
        <div className="flex flex-wrap items-start gap-4">
          {pickable.length > 1 && (
            // Held in place, unseen, where it can't be ticked: the icons
            // stay in one column.
            <input type="checkbox" aria-label={`Select ${title}`}
              className={`mt-4 shrink-0 ${batchable(e) ? "" : "invisible"}`} aria-hidden={!batchable(e)}
              disabled={busy || !batchable(e)} checked={chosen.includes(e.provider)}
              onChange={(ev) => toggle(e.provider, ev.target.checked)} />
          )}
          <AppIcon entry={entry} size={44} />
          <div className="min-w-0 flex-1">
            <p className="flex flex-wrap items-center gap-2 text-cell text-ink">
              {title}
              {e.state === "pending" ? <Pill>waiting for approval</Pill>
                : e.state === "connected" && (e.problem ? <Pill tone="warn">needs attention</Pill> : <Pill tone="ok">connected</Pill>)}
              {asks && e.state === "available" && <Pill>needs approval in {title}</Pill>}
            </p>
            {e.capabilities.length > 0 && (
              <ul className="mt-2 list-disc space-y-0.5 pl-5 text-hint text-ink-muted marker:text-ink-faint">
                {e.capabilities.map((c) => <li key={c}>{c}</li>)}
              </ul>
            )}
            {e.state === "connected" && !e.problem && (
              <p className="mt-2 text-hint text-ink-muted">
                {e.lastActivityAt ? `${title} last heard from ${appTitle} ${timeAgo(e.lastActivityAt)}.`
                  : e.connectedAt ? `${title} hasn't heard from ${appTitle} yet.` : null}
                {e.connectedAt && ` Connected ${timeAgo(e.connectedAt)}${e.connectedBy ? ` by ${e.connectedBy}` : ""}.`}
              </p>
            )}
            {e.incomplete && !e.problem && (
              <p className="mt-2 text-hint text-ink-muted">
                {appTitle} can do more with {title} since this was connected. Update to add it.
              </p>
            )}
            {asks && !e.problem && (
              <p className="mt-2 text-hint text-ink-muted">
                {e.incomplete ? "Updating" : "Connecting"} takes you to {title} to sign in and approve it there.
                It connects as whoever approves, so sign in to {title} as the person it's for.
                You'll come back here when you're done.
              </p>
            )}
            {e.replaces && (e.state === "available" || e.incomplete) && (
              <p className="mt-2 text-hint text-warn">Connecting replaces settings entered by hand in Config.</p>
            )}
            {e.problem && (
              <p className={`mt-2 text-hint ${e.state === "pending" ? "text-ink-muted" : "text-warn"}`}>
                {e.problem}
                {!e.installed && e.state === "available" && entry && (
                  <> · <Link to={paths.storeApp(e.provider)} className="underline decoration-dotted underline-offset-2 hover:text-ink">See it in the store</Link></>
                )}
              </p>
            )}
          </div>
          <div className="flex shrink-0 gap-2">
            {e.incomplete && (
              <Button size="sm" variant="primary" disabled={busy || !!e.problem} onClick={() => connect.mutate(e)}>
                {connecting ? (e.consent ? `Opening ${title}…` : "Updating…") : e.consent ? `Approve in ${title} →` : "Update"}
              </Button>
            )}
            {e.state === "available" ? (
              <Button size="sm" variant="primary" disabled={busy || !!e.problem} onClick={() => connect.mutate(e)}>
                {connecting ? (e.consent ? `Opening ${title}…` : "Connecting…") : e.consent ? `Approve in ${title} →` : "Connect"}
              </Button>
            ) : e.state === "pending" ? (
              <Button size="sm" disabled={busy} onClick={() => disconnect.mutate({ e, force: false })}>Cancel</Button>
            ) : (
              <Button size="sm" variant="danger" disabled={busy} onClick={() => disconnect.mutate({ e, force: false })}>
                Disconnect
              </Button>
            )}
          </div>
        </div>
      </Veil>
    );
  };

  // The one connection an app's own page sent the operator here for.
  const asked = () => {
    if (!ask) return null;
    const title = titleOf(ask.provider);
    const e = [...connected, ...available].find((x) => x.provider === ask.provider);
    const backTitle = back ? titleOf(back.app) : "";
    const goBack = back && <a href={back.url} className={buttonClass("secondary", "sm")}>Back to {backTitle}</a>;
    const can = !!e && !e.problem && (e.state === "available" || !!e.incomplete);
    const connecting = connect.isPending && connect.variables?.provider === ask.provider;
    let text: string;
    if (phase === "deploying") {
      text = `Connected to ${title}. ${appTitle} is redeploying to pick it up${back ? `, and you'll go back to ${backTitle} when it's ready` : ""}.`;
    } else if (phase === "done") {
      text = `Connected to ${title}, and ${appTitle} has redeployed with it.`;
    } else if (phase === "set") {
      text = `Connected to ${title}. ${redeploySentence(name, false)}`;
    } else if (phase === "failed") {
      text = `Connected to ${title}, but ${appTitle} didn't redeploy. Its History tab has the deploy log.`;
    } else if (phase === "timeout") {
      text = `Connected to ${title}. ${appTitle} is still redeploying after 15 minutes. Its History tab has the deploy log.`;
    } else if (!e) {
      text = `${appTitle} doesn't connect to ${title}.`;
    } else if (can) {
      text = `Connect ${appTitle} to ${title}?`;
    } else if (e.problem) {
      text = e.problem;
    } else {
      text = `${appTitle} is already connected to ${title}.`;
    }
    const offering = phase === "" && can ? e : undefined;
    return (
      <Veil className="mb-6 px-5 py-4">
        <div className="flex flex-wrap items-start gap-4">
          <AppIcon entry={entryFor(ask.provider)} size={44} />
          <div className="min-w-0 flex-1">
            <p className="text-cell text-ink" role="status">{text}</p>
            {offering && offering.capabilities.length > 0 && (
              <ul className="mt-2 list-disc space-y-0.5 pl-5 text-hint text-ink-muted marker:text-ink-faint">
                {offering.capabilities.map((c) => <li key={c}>{c}</li>)}
              </ul>
            )}
            {offering && (
              <p className="mt-2 text-hint text-ink-muted">
                {offering.consent
                  ? `You'll approve it in ${title} first. Then ${appTitle} redeploys to pick it up`
                  : `${appTitle} redeploys to pick it up`}
                {q.data.restarts ? ", and stops for a moment while it does." : "."}
                {back && ` You'll go back to ${backTitle} when it's ready.`}
              </p>
            )}
            {offering && offering.replaces && (
              <p className="mt-2 text-hint text-warn">Connecting replaces settings entered by hand in Config.</p>
            )}
          </div>
          <div className="flex shrink-0 gap-2">
            {offering ? (
              <>
                {back
                  ? <a href={back.url} className={buttonClass("secondary", "sm")}>Not now</a>
                  : <Button size="sm" disabled={busy} onClick={() => setAsk(null)}>Not now</Button>}
                <Button size="sm" variant="primary" disabled={busy} onClick={() => connect.mutate(offering)}>
                  {connecting ? (offering.consent ? `Opening ${title}…` : "Connecting…") : offering.consent ? `Approve in ${title} →` : "Connect"}
                </Button>
              </>
            ) : phase !== "deploying" && goBack}
          </div>
        </div>
      </Veil>
    );
  };

  return (
    <div>
      {asked()}
      {(note || error) && (
        <Veil className="mb-6 px-5 py-3">
          {note && <p className="text-cell text-ink">{note}</p>}
          {error && (
            <div className="flex flex-wrap items-center gap-3">
              <p className="text-cell text-warn">{error.text}</p>
              {error.forceProvider !== undefined && (
                <Button size="sm" variant="danger" disabled={busy}
                  onClick={() => { const e = connected.find((x) => x.provider === error.forceProvider); if (e) disconnect.mutate({ e, force: true }); }}>
                  Disconnect anyway
                </Button>
              )}
            </div>
          )}
        </Veil>
      )}

      {chosen.length > 1 && (
        <Veil className="mb-6 flex flex-wrap items-center gap-3 px-5 py-3">
          <p className="flex-1 text-cell text-ink">
            {listOf(chosen.map(titleOf))} — connected together, with one redeploy.
          </p>
          <Button size="sm" disabled={busy} onClick={() => setPicked([])}>Clear</Button>
          <Button size="sm" variant="primary" disabled={busy} onClick={() => connectMany.mutate(chosen)}>
            {connectMany.isPending ? "Connecting…" : `Connect ${chosen.length}`}
          </Button>
        </Veil>
      )}

      {connected.length === 0 && available.length === 0 ? (
        <Group title="Integrations" first>
          <p className="text-hint text-ink-muted">{appTitle} doesn't connect to any other apps.</p>
        </Group>
      ) : (
        <>
          {connected.length > 0 && (
            <Group title="Connected" first>
              <div className="space-y-3">{connected.map(card)}</div>
            </Group>
          )}
          {available.length > 0 && (
            <Group title="Available" first={connected.length === 0}>
              <div className="space-y-3">{available.map(card)}</div>
              <p className="mt-4 text-hint text-ink-muted">
                Connecting sets up everything {appTitle} needs and redeploys it
                {q.data.restarts ? ", which stops it for a moment." : "."}{" "}
                An app marked “Approve in …” takes you to that app to sign in and approve, then sends you back here.
                {pickable.length > 1 && " Tick several to connect them together with a single redeploy."}
              </p>
            </Group>
          )}
        </>
      )}
    </div>
  );
}

function redeploySentence(name: string, deploying: boolean): string {
  return deploying ? `${name} is redeploying to pick it up.` : `${name} picks it up when it next starts.`;
}

function listOf(items: string[]): string {
  if (items.length <= 2) return items.join(" and ");
  return `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;
}
