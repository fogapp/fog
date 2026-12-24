// Away access through a Cloudflare Tunnel. fogd installs and supervises
// Cloudflare's connector; which hostnames travel through it is decided in
// Cloudflare's dashboard, where fog holds no key. But the connector is told
// what it carries, and fogd asks it — so this tab can say which hostnames
// the tunnel has, where each points, and whether a request sent out to
// Cloudflare comes back through it, without the operator reading any of it
// off a dashboard.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { post, put, type TunnelHostname, type TunnelStatus, type TunnelTest } from "../../../api";
import { ErrorLine } from "../../../components/Async";
import Button, { buttonClass } from "../../../components/Button";
import CopyButton from "../../../components/CopyButton";
import Field from "../../../components/Field";
import SettingsLink from "../../../components/SettingsLink";
import { timeAgo } from "../../../lib/format";
import { useApps } from "../../../lib/useApps";
import { useErrorLine } from "../../../lib/useErrorLine";
import { rootAppQuery, settingsQuery, tunnelQuery } from "../../../queries";
import { Check, Checks, OutLink, Part, Verdict, mono } from "./parts";
import { tunnelStanding, useAway, useTunnel } from "./state";

const DASHBOARD = "https://one.dash.cloudflare.com";

// The connector token is the long string in the install command Cloudflare
// shows ("cloudflared service install eyJ…"). Pasting the whole command is
// the natural thing to do, so the token is picked out of whatever arrives.
function tokenIn(pasted: string) {
  return pasted.match(/eyJ[A-Za-z0-9+/_=-]{40,}/)?.[0] ?? pasted.trim();
}

export default function Tunnel() {
  const tunnel = useTunnel();
  const st = tunnel.data;
  const stand = tunnelStanding(st, tunnel.isError);
  const live = st?.live;
  const hosts = live?.hostnames ?? [];
  const socket = (st?.service ?? "").replace(/^unix:/, "");

  return (
    <div className="space-y-10">
      <Part title="Status">
        <Verdict tone={stand.tone} title={stand.title}>
          {st && !st.tokenConfigured && <>Create a tunnel in Cloudflare and paste its token below. Fog runs the connector and checks the rest.</>}
          {stand.working && <>Anyone with the address reaches these names; apps behind fog's sign-in still ask for it.</>}
        </Verdict>
        {st?.tokenConfigured && (
          <Checks>
            <Check
              state={st.running ? "ok" : st.installing ? "idle" : st.installError || st.lastError ? "bad" : "idle"}
              text={st.running ? <>Cloudflare's connector is running on this server{st.restarts ? ` (${st.restarts} restarts)` : ""}</> : st.installing ? "Installing Cloudflare's connector…" : "The connector is stopped"}
              detail={!st.running && (st.installError || st.lastError) && <span className="break-words font-mono">{st.installError || st.lastError}</span>}
            />
            {st.running && live && (
              <Check
                state={live.connections > 0 ? "ok" : "bad"}
                text={live.connections > 0 ? <>Connected to Cloudflare ({live.connections} connection{live.connections === 1 ? "" : "s"})</> : "Not connected to Cloudflare"}
                detail={live.connections === 0 && (st.waitingForInternet
                  ? "This server can't reach the Internet right now."
                  : "The token may belong to a tunnel that was deleted. Paste the current one below.")}
              />
            )}
            {st.running && live?.configKnown && hosts.length === 0 && (
              <Check state="warn" text="The tunnel has no public hostnames yet" detail="Nothing is reachable through it until one is added in Cloudflare — the steps are below." />
            )}
            {hosts.map((h) => <HostLine key={h.hostname} h={h} socket={socket} />)}
            {st.seenListener && (
              <Check state="ok" text={<>A visitor last came through the tunnel {timeAgo(st.seenListener)}</>} />
            )}
          </Checks>
        )}
      </Part>

      <Part title="Set up">
        <Setup st={st} socket={socket} tunnelHosts={hosts} known={!!live?.configKnown} />
      </Part>

      <Part title="Test it" description="Fog asks Cloudflare for each hostname the way a phone on cellular would, and watches the request come back through the tunnel.">
        <Test st={st} canRun={!!st?.running && hosts.length > 0} />
      </Part>
    </div>
  );
}

function HostLine({ h, socket }: { h: TunnelHostname; socket: string }) {
  if (h.points === "proxy") {
    return <Check state="ok" text={<><span className={mono}>{h.hostname}</span> goes to fog's proxy</>} />;
  }
  if (h.points === "port443") {
    return (
      <Check
        state="bad"
        text={<><span className={mono}>{h.hostname}</span> points at <span className={mono}>{h.service}</span>, where fog can't sign anyone in</>}
        detail={
          <>
            On port 443 every tunnel visitor looks like this machine, so fog refuses them all. In Cloudflare, open the
            tunnel's <span className="text-ink">Public hostnames</span>, edit this one, and set the service type to{" "}
            <span className="text-ink">UNIX</span> with this path:
            <SocketPath socket={socket} />
          </>
        }
      />
    );
  }
  return (
    <Check
      state="idle"
      text={<><span className={mono}>{h.hostname}</span> goes to <span className={mono}>{h.service}</span>, around fog's proxy</>}
      detail="Fog's sign-in and LAN-only rules don't apply to it."
    />
  );
}

function SocketPath({ socket }: { socket: string }) {
  return (
    <span className="mt-1 flex flex-wrap items-center gap-2">
      <span className="break-all font-mono text-ink">{socket}</span>
      <CopyButton text={socket} />
    </span>
  );
}

function Setup({ st, socket, tunnelHosts, known }: { st?: TunnelStatus; socket: string; tunnelHosts: TunnelHostname[]; known: boolean }) {
  const qc = useQueryClient();
  const err = useErrorLine();
  const [token, setToken] = useState("");
  const [replace, setReplace] = useState(false);

  const start = useMutation({
    mutationFn: async () => {
      const t = tokenIn(token);
      if (t) {
        await put("/api/system/secrets", { key: "cloudflare_tunnel_token", value: t });
        setToken("");
        setReplace(false);
      }
      return post("/api/tunnel/start");
    },
    onMutate: err.clear,
    // Awaited: "Starting…" holds until the tunnel's own status confirms it.
    onSuccess: () => qc.invalidateQueries({ queryKey: tunnelQuery.queryKey }),
    onError: err.fail("Start failed"),
  });
  const stop = useMutation({
    mutationFn: () => post("/api/tunnel/stop"),
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: tunnelQuery.queryKey }),
    onError: err.fail("Stop failed"),
  });

  if (!st) return <p className="text-sm text-ink-muted">Checking…</p>;
  const askToken = !st.tokenConfigured || replace;

  return (
    <div className="max-w-2xl space-y-6">
      {askToken ? (
        <div className="space-y-3">
          {!st.tokenConfigured && (
            <ol className="list-decimal space-y-1.5 pl-5 text-sm text-ink-muted">
              <li>In Cloudflare's Zero Trust dashboard, open <span className="text-ink">Networks → Tunnels</span> and create a tunnel of type <span className="text-ink">Cloudflared</span>. Any name will do.</li>
              <li>Cloudflare shows an install command. Don't run it: copy it and paste it here. Fog picks the token out and runs the connector itself.</li>
            </ol>
          )}
          {!st.tokenConfigured && <OutLink href={DASHBOARD} className={buttonClass("secondary")}>Open Cloudflare Zero Trust</OutLink>}
          <div className="max-w-lg">
            <Field label="Tunnel token, or the install command" type="password" value={token} onChange={(e) => setToken(e.target.value)}
              placeholder="cloudflared service install eyJ…" autoComplete="off" />
          </div>
          <div className="flex items-center gap-3">
            <Button variant="primary" onClick={() => start.mutate()} disabled={start.isPending || !token.trim()}>
              {start.isPending ? "Starting…" : "Save and start the tunnel"}
            </Button>
            {replace && <Button variant="ghost" onClick={() => { setReplace(false); setToken(""); }}>Cancel</Button>}
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-3">
          {st.running ? (
            <Button onClick={() => stop.mutate()} disabled={stop.isPending}>{stop.isPending ? "Stopping…" : "Stop the tunnel"}</Button>
          ) : (
            <Button variant="primary" onClick={() => start.mutate()} disabled={start.isPending || st.installing}>
              {start.isPending || st.installing ? "Starting…" : "Start the tunnel"}
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={() => setReplace(true)}>Use a different token</Button>
        </div>
      )}
      <ErrorLine error={err.error} />
      {st.tokenConfigured && <Hostnames socket={socket} tunnelHosts={tunnelHosts} known={known} />}
    </div>
  );
}

// The one thing only Cloudflare's dashboard can do: say which names travel
// the tunnel. Written with the operator's own names and fog's own socket,
// and with the names already in the tunnel left out.
function Hostnames({ socket, tunnelHosts, known }: { socket: string; tunnelHosts: TunnelHostname[]; known: boolean }) {
  const settings = useQuery(settingsQuery);
  const apps = useApps();
  const root = useQuery(rootAppQuery);
  if (!settings.data || !apps.data) return null;
  const domain = settings.data.base_domain;
  if (!domain) {
    return (
      <p className="text-sm text-ink-muted">
        Tunnel hostnames reuse the names fog's proxy already serves, which need a domain. Set one up under{" "}
        <SettingsLink to="network/domain" />, then come back.
      </p>
    );
  }
  // Straight from the status rows, which already resolve custom hosts.
  // The domain itself, once it sends people to an app.
  const rootOn = !!root.data?.app;
  const all = ["fog." + domain, ...(rootOn ? [domain] : []), ...apps.data.flatMap((a) => a.hosts ?? [])];
  const inTunnel = new Set(tunnelHosts.map((h) => h.hostname));
  const missing = known ? all.filter((h) => !inTunnel.has(h)) : all;
  return (
    <div className="space-y-3 rounded-lg border border-edge p-4">
      <p className="text-sm font-medium text-ink">Add a name to the tunnel</p>
      <ol className="list-decimal space-y-1.5 pl-5 text-sm text-ink-muted">
        <li>In Cloudflare, open your tunnel and choose <span className="text-ink">Public hostnames → Add a public hostname</span>.</li>
        <li>
          Enter the name's subdomain, and pick <span className={mono}>{domain}</span> as the domain
          {rootOn && <> (for <span className={mono}>{domain}</span> itself, leave the subdomain empty)</>}.
        </li>
        <li>
          Set the service type to <span className="text-ink">UNIX</span> and paste this path:
          <SocketPath socket={socket} />
        </li>
      </ol>
      <OutLink href={DASHBOARD} className={buttonClass("secondary")}>Open Cloudflare Zero Trust</OutLink>
      {missing.length > 0 ? (
        <p className="text-xs text-ink-muted">
          {known ? "Names fog serves that aren't in the tunnel yet" : "Names fog serves"}:{" "}
          <span className="break-words font-mono">{missing.join("  ")}</span>
        </p>
      ) : (
        <p className="text-xs text-ink-muted">Every name fog serves is in the tunnel.</p>
      )}
      {rootOn && missing.includes(domain) && (
        <p className="text-xs text-ink-muted">
          For <span className="font-mono">{domain}</span> itself, Cloudflare first says a record already exists: fog keeps
          one there so the domain works at home. Delete that A record under your domain's{" "}
          <span className="text-ink">DNS → Records</span>, then save the hostname again. Fog leaves the tunnel's record alone.
        </p>
      )}
      <p className="text-xs text-ink-muted">
        Add <span className="font-mono">fog.{domain}</span> if you want fog itself, and apps that sign in through it,
        away from home. Don't add a wildcard (<span className="font-mono">*.{domain}</span>): fog keeps that record for
        the names at home. A name in the tunnel goes through Cloudflare from home too.
      </p>
    </div>
  );
}

function Test({ st, canRun }: { st?: TunnelStatus; canRun: boolean }) {
  const away = useAway();
  const err = useErrorLine();
  const [result, setResult] = useState<TunnelTest>();
  const test = useMutation({
    mutationFn: () => post<TunnelTest>("/api/tunnel/test"),
    onMutate: err.clear,
    onSuccess: setResult,
    onError: err.fail("The test couldn't run"),
  });

  if (!canRun) {
    return (
      <p className="text-sm text-ink-muted">
        {!st?.tokenConfigured
          ? "Available once the tunnel is set up."
          : !st.running
            ? "Start the tunnel to test it."
            : "Available once the tunnel has a hostname. In Cloudflare, the tunnel itself should already read Healthy under Networks → Tunnels."}
      </p>
    );
  }
  const passed = result?.results.filter((r) => r.ok).length ?? 0;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <Button variant={result ? "secondary" : "primary"} onClick={() => test.mutate()} disabled={test.isPending}>
          {test.isPending ? "Testing…" : result ? "Test again" : "Test the tunnel"}
        </Button>
        {result && !test.isPending && (
          <span className={`text-sm ${passed === result.results.length ? "text-accent" : "text-warn"}`}>
            {passed} of {result.results.length} hostname{result.results.length === 1 ? "" : "s"} answered through the tunnel
          </span>
        )}
      </div>
      <ErrorLine error={err.error} />
      {result && (
        <Checks>
          {result.results.map((r) => (
            <Check
              key={r.hostname}
              state={r.ok ? "ok" : "bad"}
              text={<><span className={mono}>{r.hostname}</span>{r.ok ? (r.road ? " came back through the tunnel to fog" : ` answered through Cloudflare (${r.status})`) : " didn't pass"}</>}
              detail={r.problem}
            />
          ))}
        </Checks>
      )}
      {away.data?.tunnel443 && (!away.data.tunnel || away.data.tunnel443.at > away.data.tunnel.at) && (
        <Checks>
          <Check state="bad" text={<>A visitor arrived {timeAgo(away.data.tunnel443.at)} through the tunnel on port 443</>} detail="Fog refused to sign them in. The hostname they used needs the UNIX service above." />
        </Checks>
      )}
      {away.data?.beaconUrl && (
        <p className="text-xs text-ink-muted">
          To see it yourself, open a hostname above on a phone with Wi-Fi off.
        </p>
      )}
    </div>
  );
}
