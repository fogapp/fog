// The three ways in, each reduced to one answer — does it work as it
// stands? — from what fogd has established. The overview cards, the page's
// status line and each tab's verdict all read the same answer from here.

import { useQuery } from "@tanstack/react-query";
import type { AwayStatus, ReachStatus, TunnelStatus, VpnStatus } from "../../../api";
import { paths } from "../../../lib/paths";
import { awayQuery, reachQuery, tunnelQuery, vpnQuery } from "../../../queries";
import type { Tone } from "./parts";

export const AWAY_TABS = ["tailscale", "tunnel", "port"] as const;
export type AwayTab = (typeof AWAY_TABS)[number];

// A link to one tab of the page (the first is the page itself).
export const awayTab = (tab: AwayTab) =>
  paths.settings("network/away") + (tab === AWAY_TABS[0] ? "" : `?tab=${tab}`);

export interface Standing {
  tone: Tone;
  // A word or two for a card's corner: "Working", "Off", "Needs attention".
  short: string;
  // The verdict's own sentence.
  title: string;
  working: boolean;
}

const standing = (tone: Tone, short: string, title: string): Standing => ({ tone, short, title, working: tone === "ok" });
const CHECKING = standing("idle", "Checking…", "Checking…");
const UNAVAILABLE = standing("idle", "Unknown", "Status unavailable");

export function useReach(enabled = true) {
  return useQuery({
    ...reachQuery,
    enabled,
    // The keeper checks every five minutes on its own; polling here only
    // has to catch the beacon hit and a Refresh that just ran.
    refetchInterval: 15_000,
  });
}

export function useAway() {
  return useQuery({ ...awayQuery, refetchInterval: 5000 });
}

export function useVpn() {
  return useQuery({ ...vpnQuery, refetchInterval: 5000 });
}

export function useTunnel() {
  return useQuery({ ...tunnelQuery, refetchInterval: 5000 });
}

// A sighting on the host's own address that is newer than any over the
// tailnet: the mark of a tailnet device whose address fog can't see.
export function tailnetMasked(away?: AwayStatus) {
  return !!away?.host && (!away.tailnet || away.host.at > away.tailnet.at);
}

export function tailscaleStanding(st?: VpnStatus, isError = false, away?: AwayStatus): Standing {
  if (!st) return isError ? UNAVAILABLE : CHECKING;
  const snap = st.snapshot;
  if (st.installing) return standing("idle", "Installing…", "Installing Tailscale…");
  if (!st.running) {
    if (st.installError || st.lastError) return standing("warn", "Failing", "Tailscale isn't staying up");
    return standing("idle", "Off", st.installed ? "Off" : "Not set up");
  }
  if (!st.statusKnown || !snap) return standing("idle", "Starting…", "Starting…");
  if (snap.backendState === "NeedsLogin") return standing("warn", "Sign in", "Waiting for you to sign in to Tailscale");
  if (snap.backendState === "NeedsMachineAuth") return standing("warn", "Approve", "Waiting for this server to be approved in your tailnet");
  if (!snap.online) return standing("warn", "Connecting…", "Connecting to your tailnet…");
  if (!snap.routeApproved) return standing("warn", "One step left", "One step left: approve the route in Tailscale");
  if (tailnetMasked(away)) return standing("warn", "Check sign-in", "Connected, but fog can't see who is visiting");
  return standing("ok", "Working", "Working — devices on your tailnet reach fog from anywhere");
}

export function tunnelStanding(st?: TunnelStatus, isError = false): Standing {
  if (!st) return isError ? UNAVAILABLE : CHECKING;
  if (!st.tokenConfigured) return standing("idle", "Not set up", "Not set up");
  if (st.waitingForInternet) return standing("warn", "Offline", "Waiting for the Internet — the tunnel carries nothing until it is back");
  if (st.installing) return standing("idle", "Installing…", "Installing Cloudflare's connector…");
  if (!st.running) {
    if (st.installError || st.lastError) return standing("warn", "Failing", "The connector isn't staying up");
    return standing("idle", "Off", "Off");
  }
  const live = st.live;
  if (!live) {
    // An older connector, or one still starting: go by what has arrived.
    return st.seenListener && (!st.seenEdge || st.seenListener >= st.seenEdge)
      ? standing("ok", "Working", "Working — visitors are arriving through the tunnel")
      : standing("idle", "Starting…", "Running — waiting for the connector to report");
  }
  if (live.connections === 0) return standing("warn", "Not connected", "Running, but not connected to Cloudflare");
  if (!live.configKnown) return standing("idle", "Connected", "Connected to Cloudflare");
  const hosts = live.hostnames ?? [];
  if (hosts.length === 0) return standing("warn", "One step left", "One step left: add a hostname in Cloudflare");
  const wrong = hosts.filter((h) => h.points === "port443").length;
  if (wrong > 0) {
    return standing("warn", "Needs a change", `${wrong} of ${hosts.length} hostname${hosts.length === 1 ? "" : "s"} ${wrong === 1 ? "points" : "point"} at the wrong place in Cloudflare`);
  }
  return standing("ok", "Working", `Working — ${hosts.length} hostname${hosts.length === 1 ? "" : "s"} reachable from anywhere`);
}

// Proof from outside counts only for the current public address; a passing
// self-test from inside is proof too (loopback applies the forward rules).
export function portConfirmed(st: ReachStatus) {
  return (!!st.beacon?.public && !st.beaconStale) || st.hairpin === "ok";
}

export function portStanding(st?: ReachStatus, isError = false): Standing {
  if (!st) return isError ? UNAVAILABLE : CHECKING;
  if (!st.domain) return standing("idle", "Needs a domain", "Needs a domain first");
  if (st.target !== "wan") return standing("idle", "Off", "Off — nothing is open to the internet");
  if (st.nat === "cgnat") return standing("warn", "Can't work here", "Can't work here: your ISP shares your address with other customers");
  if (portConfirmed(st)) {
    return st.hairpin === "failed"
      ? standing("warn", "Outside only", "Works from outside, but not from home")
      : standing("ok", "Working", "Working — your apps answer from anywhere");
  }
  if (st.failing || st.portMap.error) return standing("warn", "Not working yet", "On, but not working yet");
  return standing("warn", "Not confirmed", "On — not yet confirmed from outside");
}
