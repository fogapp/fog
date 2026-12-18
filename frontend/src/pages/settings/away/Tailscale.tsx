// Away access over Tailscale. fog joins the operator's own tailnet and
// advertises one route — its own LAN address — so every name resolves and
// connects from anywhere exactly as it does at home, with nothing opened to
// the internet.
//
// fog does all of it but three things, which belong to the operator's
// Tailscale account: signing this server in (one link), approving the
// route (one tick), and putting Tailscale on the devices they travel with.
// So the tab's job is to say which of those is outstanding, and never to
// guess.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { post, put, type VpnStatus } from "../../../api";
import { ErrorLine, errorText } from "../../../components/Async";
import Button, { buttonClass } from "../../../components/Button";
import CopyButton from "../../../components/CopyButton";
import Field from "../../../components/Field";
import SettingsLink from "../../../components/SettingsLink";
import { formatDate, timeAgo } from "../../../lib/format";
import { useErrorLine } from "../../../lib/useErrorLine";
import { settingsQuery, vpnQuery } from "../../../queries";
import { Check, Checks, OutLink, Part, Verdict, mono } from "./parts";
import { tailnetMasked, tailscaleStanding, useAway, useVpn } from "./state";

const ADMIN_MACHINES = "https://login.tailscale.com/admin/machines";
const ADMIN_KEYS = "https://login.tailscale.com/admin/settings/keys";
const DOWNLOAD = "https://tailscale.com/download";

const DAY = 86_400_000;

export default function Tailscale() {
  const vpn = useVpn();
  const away = useAway();
  const settings = useQuery(settingsQuery);
  const st = vpn.data;
  const snap = st?.statusKnown ? st.snapshot : undefined;
  const stand = tailscaleStanding(st, vpn.isError, away.data);
  const domain = settings.data?.base_domain ?? "";
  const lanIp = (st?.route ?? "").split(",")[0].replace(/\/\d+$/, "");
  const up = !!st?.running && !!snap?.online;

  return (
    <div className="space-y-10">
      <Part title="Status">
        <Verdict tone={stand.tone} title={stand.title}>
          {!st?.running && !st?.installing && (
            <>Turn it on below. Fog installs Tailscale itself and gives you one link to sign in with.</>
          )}
          {stand.working && <>Open <span className={mono}>{domain ? `fog.${domain}` : "fog's usual address"}</span> on any device signed in to your tailnet — the same names and certificate as at home.</>}
        </Verdict>
        {st && (st.running || st.installing || st.installError || st.lastError || st.upError) && (
          <Checks>
            <Check
              state={st.running ? "ok" : st.installing ? "idle" : "bad"}
              text={st.running ? <>Tailscale is running on this server{st.version ? ` (${st.version})` : ""}</> : st.installing ? "Installing Tailscale…" : "Tailscale isn't running"}
              detail={!st.running && (st.installError || st.lastError) && <span className="break-words font-mono">{st.installError || st.lastError}</span>}
            />
            {st.running && (
              <Check
                state={!snap ? "idle" : snap.backendState === "Running" && snap.online ? "ok" : "warn"}
                text={
                  !snap ? "Asking Tailscale how it stands…"
                    : snap.backendState === "NeedsLogin" ? "Not signed in to a tailnet yet"
                      : snap.backendState === "NeedsMachineAuth" ? "Signed in, waiting for an admin of your tailnet to approve this server"
                        : !snap.online ? "Signed in, connecting…"
                          : <>Signed in{snap.tailnet ? <> to <span className={mono}>{snap.tailnet}</span></> : ""} as <span className={mono}>{snap.dnsName || snap.tailnetIp || "this server"}</span></>
                }
                detail={st.upError && !up && <span className="break-words font-mono">{st.upError}</span>}
              />
            )}
            {up && snap && (
              <Check
                state={snap.routeApproved ? "ok" : "bad"}
                text={snap.routeApproved
                  ? <>Route <span className={mono}>{st.route}</span> approved — your devices are sent here</>
                  : <>Route <span className={mono}>{st.route}</span> is waiting for your approval</>}
                detail={!snap.routeApproved && "Nothing connects until it is approved. It's one tick in Tailscale's console — the step is below."}
              />
            )}
            {up && snap?.routeApproved && <KeyExpiry at={snap.keyExpiry} />}
            {up && snap?.routeApproved && (
              <Check
                state={snap.devices > 0 ? "ok" : "warn"}
                text={snap.devices > 0
                  ? <>{snap.devices} other device{snap.devices === 1 ? "" : "s"} in your tailnet, {snap.devicesOnline} connected now</>
                  : "No other device has joined your tailnet yet"}
                detail={snap.devices === 0 && <>There is nothing to reach fog from. <a href={DOWNLOAD} target="_blank" rel="noreferrer" className="underline">Install Tailscale</a> on your phone or laptop and sign in with the same account.</>}
              />
            )}
            {st.routeError && !st.route && <Check state="bad" text="Nothing to advertise yet" detail={st.routeError} />}
            {st.notes?.map((n) => <Check key={n} state="warn" text={n} />)}
            {snap?.health?.map((h) => <Check key={h} state="idle" text={h} />)}
          </Checks>
        )}
      </Part>

      <Part title="Set up">
        <Setup st={st} />
      </Part>

      <Part title="Test it" description="Only a device that isn't at home can prove this, so the test is a link to open from one.">
        {!up || !snap?.routeApproved ? (
          <p className="text-sm text-ink-muted">Available once Tailscale is connected and the route is approved.</p>
        ) : (
          <>
            <ol className="list-decimal space-y-1.5 pl-5 text-sm text-ink-muted">
              <li>On a phone or laptop, <a href={DOWNLOAD} target="_blank" rel="noreferrer" className="underline">install Tailscale</a> and sign in with the same account. Nothing needs configuring: the route arrives on its own.</li>
              <li>Turn Wi-Fi off, or join any network that isn't this one, and leave Tailscale on.</li>
              <li>
                Open this link:
                <TestLink url={away.data?.beaconUrl || (lanIp ? `http://${lanIp}` : "")} />
              </li>
            </ol>
            <Checks>
              {away.data?.tailnet && !tailnetMasked(away.data) ? (
                <Check state="ok" text={<>Reached over Tailscale {timeAgo(away.data.tailnet.at)}, from <span className={mono}>{away.data.tailnet.ip}</span></>} />
              ) : tailnetMasked(away.data) && away.data?.host ? (
                <Check
                  state="bad"
                  text={<>A visit arrived {timeAgo(away.data.host.at)} from this server's own address (<span className={mono}>{away.data.host.ip}</span>)</>}
                  detail="If that was your device on Tailscale, its address is being rewritten on the way in. Fog can't tell it from an app on this machine, so it shows pages that need no sign-in and refuses to sign anyone in. That is a fault in how fog and Tailscale are wired on this server, not in your device."
                />
              ) : away.data?.beaconUrl ? (
                <Check state="idle" text="Not yet opened from a device on your tailnet" detail="This line turns green by itself when the link is opened." />
              ) : (
                <Check state="idle" text="Fog has no domain, so it can't watch for the visit" detail={<>If fog's page opens at that address, it works. With a domain (<SettingsLink to="network/domain" />) the same names work away from home, and this test reports back here.</>} />
              )}
            </Checks>
          </>
        )}
      </Part>
    </div>
  );
}

function TestLink({ url }: { url: string }) {
  if (!url) return null;
  return (
    <span className="mt-1 flex flex-wrap items-center gap-2">
      <span className="break-all font-mono text-ink">{url}</span>
      <CopyButton text={url} />
    </span>
  );
}

// A node key runs out 180 days after joining unless expiry is switched off
// for the machine — and when it does, fog drops off the tailnet until
// someone signs it in again, which can't be done from away.
function KeyExpiry({ at }: { at?: string }) {
  if (!at) return <Check state="ok" text="This server's Tailscale key never expires" />;
  const days = Math.floor((new Date(at).getTime() - Date.now()) / DAY);
  const fix = <>To stop it lapsing while you're away, open <a href={ADMIN_MACHINES} target="_blank" rel="noreferrer" className="underline">Machines</a> in Tailscale, choose this server's menu, and pick <span className="text-ink">Disable key expiry</span>.</>;
  if (days < 0) return <Check state="bad" text="This server's Tailscale key has expired" detail="Sign in again below." />;
  return (
    <Check
      state={days <= 30 ? "warn" : "idle"}
      text={<>This server's Tailscale key expires {days === 0 ? "today" : `in ${days} day${days === 1 ? "" : "s"}`} ({formatDate(at)})</>}
      detail={<>When it does, fog leaves your tailnet until someone signs it in again from home. {fix}</>}
    />
  );
}

// What fog needs from the operator, in the order it needs it: turn it on,
// sign in, approve the route. Each appears only while it is the next thing.
function Setup({ st }: { st?: VpnStatus }) {
  const qc = useQueryClient();
  const err = useErrorLine();
  const [key, setKey] = useState("");
  const [withKey, setWithKey] = useState(false);
  const snap = st?.statusKnown ? st.snapshot : undefined;
  const joined = !!snap?.haveNodeKey && snap.backendState !== "NeedsLogin";

  const start = useMutation({
    mutationFn: async () => {
      const k = key.trim();
      // A key pasted over an existing login is a request to move fog to
      // that tailnet, which Tailscale won't do without logging out first.
      const reauth = !!k && joined;
      if (k) {
        await put("/api/system/secrets", { key: "tailscale_auth_key", value: k });
        setKey("");
      }
      return post("/api/vpn/start", { reauth });
    },
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: vpnQuery.queryKey }),
    onError: err.fail("Couldn't turn it on"),
  });
  const stop = useMutation({
    mutationFn: () => post("/api/vpn/stop"),
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: vpnQuery.queryKey }),
    onError: err.fail("Couldn't turn it off"),
  });

  if (!st) return <p className="text-sm text-ink-muted">Checking…</p>;
  const needsLogin = st.running && snap?.backendState === "NeedsLogin";
  const needsRoute = st.running && !!snap?.online && !snap.routeApproved;

  return (
    <div className="max-w-2xl space-y-4">
      {!st.running && (
        <div className="space-y-2">
          <Button variant="primary" onClick={() => start.mutate()} disabled={start.isPending || st.installing}>
            {start.isPending || st.installing ? "Starting…" : "Turn on Tailscale"}
          </Button>
          <p className="text-sm text-ink-muted">
            Fog downloads Tailscale, starts it, and shows a sign-in link here. Tailscale is free for personal use; signing
            in with a Google, Apple, Microsoft or GitHub account creates your tailnet if you don't have one.
          </p>
        </div>
      )}

      {needsLogin && (
        <div className="space-y-2 rounded-lg border border-warn/40 bg-warn/5 p-4">
          <p className="text-sm font-medium text-ink">Sign this server in to your tailnet</p>
          {snap?.authUrl ? (
            <OutLink href={snap.authUrl} className={buttonClass("primary")}>Sign in to Tailscale</OutLink>
          ) : (
            <p className="text-sm text-ink-muted">Getting a sign-in link from Tailscale…</p>
          )}
          <p className="text-xs text-ink-muted">It opens Tailscale's own page. Approve the device there and this page carries on by itself.</p>
        </div>
      )}

      {needsRoute && (
        <div className="space-y-2 rounded-lg border border-warn/40 bg-warn/5 p-4">
          <p className="text-sm font-medium text-ink">Approve the route</p>
          <ol className="list-decimal space-y-1 pl-5 text-sm text-ink-muted">
            <li>Open Machines and find <span className={mono}>{snap?.dnsName?.split(".")[0] || "this server"}</span>. It carries a <span className="text-ink">Subnets</span> badge.</li>
            <li>In its menu choose <span className="text-ink">Edit route settings</span> and tick <span className={mono}>{st.route}</span>.</li>
          </ol>
          <OutLink href={ADMIN_MACHINES} className={buttonClass("primary")}>Open Machines in Tailscale</OutLink>
          <p className="text-xs text-ink-muted">
            This page notices within a few seconds. To have it approved automatically next time (a new router changes
            the address), add an <span className="font-mono">autoApprovers</span> entry for{" "}
            <span className="font-mono">{st.route}</span> to your tailnet's access controls.
          </p>
        </div>
      )}

      {st.running && !needsLogin && !needsRoute && snap?.online && (
        <p className="text-sm text-ink-muted">
          Nothing more is needed here. On each device you travel with, install Tailscale and sign in with the same
          account.
        </p>
      )}

      {st.running && (
        <div className="flex flex-wrap items-center gap-3">
          <Button onClick={() => stop.mutate()} disabled={stop.isPending}>{stop.isPending ? "Turning off…" : "Turn off"}</Button>
          <span className="text-xs text-ink-muted">
            Turning it off withdraws the route first, so devices at home fall back to the LAN. The server stays in your
            tailnet; remove it in Tailscale's console if you want it gone.
          </span>
        </div>
      )}
      <ErrorLine error={err.error} />

      <div className="space-y-3 border-t border-hair pt-3">
        <Button variant="ghost" size="sm" className="-ml-2" onClick={() => setWithKey(!withKey)} aria-expanded={withKey}>
          {joined ? "Move to a different tailnet with an auth key" : "Use an auth key instead of signing in"}
        </Button>
        {withKey && (
          <div className="max-w-lg space-y-3">
            <Field
              label="Auth key"
              type="password"
              value={key}
              onChange={(e) => setKey(e.target.value)}
              placeholder={st.keyConfigured ? "•••••• (saved — enter only to replace)" : "tskey-auth-…"}
              hint={<>For setting up without a browser. Generate one under <a href={ADMIN_KEYS} target="_blank" rel="noreferrer" className="underline">Settings → Keys</a> in Tailscale. It's used once to join and then only stored.</>}
            />
            <Button onClick={() => start.mutate()} disabled={start.isPending || !key.trim()}>
              {joined ? "Rejoin with this key" : "Join with this key"}
            </Button>
          </div>
        )}
        <RoutesOverride st={st} />
      </div>
    </div>
  );
}

// The route is derived from fog's LAN address and needs no attention in the
// normal case, so the override is a quiet line rather than a field — but
// someone reaching the whole LAN through fog needs it.
function RoutesOverride({ st }: { st: VpnStatus }) {
  const qc = useQueryClient();
  const [value, setValue] = useState("");
  const [open, setOpen] = useState(false);
  const [saved, setSaved] = useState(false);
  const err = useErrorLine();
  const save = useMutation({
    mutationFn: () => put("/api/vpn/routes", { routes: value.trim() }),
    onMutate: err.clear,
    onSuccess: () => {
      setSaved(true);
      return qc.invalidateQueries({ queryKey: vpnQuery.queryKey });
    },
    onError: (e) => {
      setSaved(false);
      err.set(errorText(e, "Save failed"));
    },
  });
  return (
    <div className="space-y-3">
      <Button variant="ghost" size="sm" className="-ml-2" onClick={() => setOpen(!open)} aria-expanded={open}>
        Advertise a different route
      </Button>
      {open && (
        <div className="max-w-lg space-y-3">
          <Field
            label="Routes"
            value={value}
            onChange={(e) => { setValue(e.target.value); setSaved(false); }}
            placeholder={st.route || "192.168.1.0/24"}
            hint="Leave empty for this server's own address alone, which is all fog's names need. A whole network (192.168.1.0/24) reaches other devices at home too, but collides with any network numbered the same way where you are."
          />
          <div className="flex items-center gap-3">
            <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? "Saving…" : "Save route"}</Button>
            {saved && <span className="text-xs text-accent">Saved — approve the new route in Tailscale.</span>}
          </div>
          <ErrorLine error={err.error} />
        </div>
      )}
    </div>
  );
}
