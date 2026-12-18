// Away access by a forwarded port: *.<domain> points at the address the
// internet sees the house at, and the router sends port 443 here. fog keeps
// the record current as the ISP changes the address and asks the router for
// the port itself (UPnP / NAT-PMP), so the whole method is one switch —
// and every line below is a fact the keeper established, never an
// assumption: the public address it learned, what the router said, and
// whether anyone has actually reached the house from outside.

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { post, put, type ReachResponse, type ReachStatus } from "../../../api";
import { ErrorLine, Loading } from "../../../components/Async";
import Button from "../../../components/Button";
import CopyButton from "../../../components/CopyButton";
import SettingsLink from "../../../components/SettingsLink";
import Toggle from "../../../components/Toggle";
import { timeAgo, timeUntil } from "../../../lib/format";
import { useErrorLine } from "../../../lib/useErrorLine";
import { domainStatusKey, reachQuery } from "../../../queries";
import { Check, Checks, Part, Verdict, mono } from "./parts";
import { awayTab, portConfirmed, portStanding, useReach } from "./state";

export default function PortForward() {
  const qc = useQueryClient();
  const reach = useReach();
  const st = reach.data?.status;
  const err = useErrorLine();
  const stand = portStanding(st, reach.isError);

  const landed = (r: ReachResponse) => {
    qc.setQueryData(reachQuery.queryKey, r);
    qc.invalidateQueries({ queryKey: domainStatusKey });
    return qc.invalidateQueries({ queryKey: reachQuery.queryKey });
  };
  const update = useMutation({
    mutationFn: (body: { target: "lan" | "wan"; portMap?: boolean }) => put<ReachResponse>("/api/domain/reach", body),
    onMutate: err.clear,
    onSuccess: landed,
    onError: err.fail("Couldn't change where DNS points"),
  });
  const refresh = useMutation({
    mutationFn: () => post<ReachResponse>("/api/domain/refresh"),
    onMutate: err.clear,
    onSuccess: landed,
    onError: err.fail("Refresh failed"),
  });

  if (!st && !reach.isError) return <Loading label="Checking where your names point…" />;
  if (!st) return <p className="text-sm text-ink-muted">Status unavailable.</p>;

  const busy = update.isPending || refresh.isPending;
  const wan = st.target === "wan";
  const cgnat = st.nat === "cgnat";
  const others = (
    <>
      <Link to={awayTab("tailscale")} replace className="underline">Tailscale</Link> and{" "}
      <Link to={awayTab("tunnel")} replace className="underline">Cloudflare Tunnel</Link>
    </>
  );

  return (
    <div className="space-y-10">
      <Part title="Status">
        <Verdict tone={stand.tone} title={stand.title}>
          {!st.domain ? (
            <>A forwarded port needs names to point at it. Set a domain up under <SettingsLink to="network/domain" /> first. {others} work without one.</>
          ) : cgnat ? (
            <>No port forward can reach this house. {others} both work behind it.</>
          ) : !wan ? (
            <><span className={mono}>*.{st.domain}</span> resolves to this server's LAN address{st.lanIp ? <> (<span className="font-mono">{st.lanIp}</span>)</> : null}. Names work at home only.</>
          ) : stand.working ? (
            <>Open <span className={mono}>fog.{st.domain}</span> from anywhere. Anything without fog's sign-in is open to the internet too.</>
          ) : null}
        </Verdict>
        {wan && <Report st={st} />}
      </Part>

      {st.domain && (
        <Part title="Set up">
          <div className="max-w-2xl space-y-4">
            <Toggle
              checked={wan}
              disabled={busy}
              onChange={(on) => update.mutate({ target: on ? "wan" : "lan" })}
              label="Open fog to the internet on port 443"
              className="text-sm text-ink"
            />
            <p className="text-sm text-ink-muted">
              {wan
                ? "Fog re-checks your home's public address every few minutes, rewrites the DNS record when your ISP changes it, and keeps the router's port open."
                : "Fog points your names at your home's public address, keeps them right as the address changes, and asks the router to send port 443 here. There is nothing to fill in."}
              {" "}Apps that don't use fog's sign-in become reachable by anyone who has their address.
            </p>
            {wan && !cgnat && (
              <Toggle checked={st.portMap.enabled} disabled={busy} onChange={(on) => update.mutate({ target: "wan", portMap: on })}
                label="Ask the router to open the ports automatically (UPnP / NAT-PMP)" />
            )}
            <ErrorLine error={err.error} />
          </div>
        </Part>
      )}

      {wan && (
        <Part title="Test it" description="Fog tests the forward from inside on its own. Only a device outside the house can prove the rest.">
          <Proof st={st} beaconUrl={reach.data?.beaconUrl} />
          <div className="flex flex-wrap items-center gap-3">
            <Button onClick={() => refresh.mutate()} disabled={busy}>{refresh.isPending ? "Checking…" : "Check again now"}</Button>
            <span className="text-xs text-ink-muted">
              {st.checkedAt ? <>checked {timeAgo(st.checkedAt)}</> : "not checked yet"}
              {st.confirmedAt && <> · record confirmed {timeAgo(st.confirmedAt)}</>}
            </span>
          </div>
        </Part>
      )}
    </div>
  );
}

// One line per link in the chain: public address, DNS record, router.
function Report({ st }: { st: ReachStatus }) {
  const pm = st.portMap;
  const recordOk = !!st.recordIp && st.recordIp === st.desiredIp && !st.lastError;
  const opened = pm.opened ?? [];
  const confirmed = portConfirmed(st);
  const manual = (
    <>
      Forward TCP 443 (and 80) to <span className="font-mono">{st.lanIp}</span> in the router's settings
      {st.gateway && <> — usually at <a className="underline" href={`http://${st.gateway}`} target="_blank" rel="noreferrer">http://{st.gateway}</a></>}.
      Look for "Port forwarding", "Virtual server" or "NAT".
    </>
  );
  return (
    <Checks>
      <Check state={st.publicIp ? "ok" : "bad"}
        text={st.publicIp ? <>Your home's public address is <span className={mono}>{st.publicIp}</span></> : "Public address unknown"}
        detail={st.publicIpError} />
      <Check state={recordOk ? "ok" : st.desiredIp ? "warn" : "idle"}
        text={recordOk
          ? <><span className={mono}>*.{st.domain}</span> points at it</>
          : st.recordIp
            ? <>DNS still holds <span className={mono}>{st.recordIp}</span>, should be <span className={mono}>{st.desiredIp}</span></>
            : "DNS record not written yet"}
        detail={st.lastError} />
      {st.nat === "cgnat" ? (
        <Check state="bad" text="Your ISP puts this house behind carrier-grade NAT"
          detail={<>The router's own internet address ({pm.externalIp}) isn't the one the world sees ({st.publicIp}), so nothing forwarded on the router is reachable.</>} />
      ) : !pm.enabled ? (
        <Check state={confirmed ? "ok" : "idle"} text="Automatic port opening is off" detail={manual} />
      ) : opened.includes(443) ? (
        <Check state="ok"
          text={<>The router opened port{opened.length > 1 ? "s" : ""} {opened.join(" and ")} when fog asked ({pm.method === "upnp" ? "UPnP" : "NAT-PMP"})</>}
          detail={<>{pm.permanent ? "Kept until fog releases it." : `Fog renews it on its own${pm.expiresAt ? `; the current lease runs out ${timeUntil(pm.expiresAt)}` : ""}.`}
            {pm.failed && Object.keys(pm.failed).length > 0 && <> Port {Object.keys(pm.failed).join(", ")} was refused: {Object.values(pm.failed).join("; ")} — only 443 is needed.</>}</>} />
      ) : (
        <Check state={confirmed ? "ok" : "bad"}
          text={confirmed ? "The router didn't open the ports when asked, but the house is reachable" : "The router didn't open the ports when fog asked"}
          detail={<>
            {pm.error && <span className="block font-mono">{pm.error}</span>}
            {manual} Or turn on UPnP in the router and press Check again.
          </>} />
      )}
    </Checks>
  );
}

// Proof, from inside (fog's own handshake with its public address) and
// from outside (someone opening the link).
function Proof({ st, beaconUrl }: { st: ReachStatus; beaconUrl?: string }) {
  const confirmed = portConfirmed(st);
  const outside = !!st.beacon?.public && !st.beaconStale;
  return (
    <Checks>
      <Check state={st.hairpin === "ok" ? "ok" : st.hairpin === "failed" ? (confirmed ? "bad" : "warn") : "idle"}
        text={st.hairpin === "ok"
          ? "Fog reached itself at the public address — the forward works, and so do devices at home"
          : st.hairpin === "failed"
            ? st.hairpinAnswerer
              ? "Fog's own test reached something else on port 443 — the router's own admin page, most likely"
              : confirmed
                ? "Reachable from outside, but not from inside: this router has no NAT loopback"
                : "Fog couldn't reach itself at the public address — a missing forward, or a router without NAT loopback"
            : "Fog hasn't tested itself at the public address yet"}
        detail={st.hairpin === "failed" && (
          <>
            {st.hairpinError && <span className="block font-mono">{st.hairpinError}</span>}
            {st.hairpinAnswerer ? (
              <>The certificate at <span className="font-mono">{st.publicIp}:443</span> is for <span className="font-mono">{st.hairpinAnswerer}</span>, not fog.
                Port 443 is taken, which is also why the router refused to open it. Add a manual forward of external port 443 to{" "}
                <span className="font-mono">{st.lanIp}</span>; it takes priority over the router's own page.</>
            ) : confirmed && <>Devices at home can't reach the names until the router's NAT loopback (hairpin) is enabled, or{" "}
              <span className="font-mono">{st.domain}</span> gets a local DNS override to <span className="font-mono">{st.lanIp}</span> in the router.</>}
          </>
        )} />
      <Check state={outside ? "ok" : st.beacon ? "warn" : "idle"}
        text={outside && st.beacon
          ? <>Reached from outside {timeAgo(st.beacon.at)}, from <span className={mono}>{st.beacon.ip}</span></>
          : st.beacon?.public
            ? <>Confirmed from outside {timeAgo(st.beacon.at)}, but under a previous public address ({st.beacon.publicIp}) — confirm again</>
            : st.beacon
              ? <>The last visit came from inside the house ({timeAgo(st.beacon.at)}), which proves nothing about outside</>
              : "Not yet confirmed from outside"}
        detail={!outside && beaconUrl && (
          <span className="flex flex-wrap items-center gap-2">
            <span>Open this on a phone with Wi-Fi off. This line turns green by itself:</span>
            <span className="break-all font-mono text-ink">{beaconUrl}</span>
            <CopyButton text={beaconUrl} />
          </span>
        )} />
    </Checks>
  );
}
