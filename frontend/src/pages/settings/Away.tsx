// Settings › Network › Away access: reaching fog when you're not at home.
//
// fog has three ways in, and they used to live on three pages that never
// mentioned each other. Here they stand side by side — what each one is,
// what it costs, whether it works right now — and each has a tab built the
// same way: how it stands, what it needs from you, how to prove it. fog
// does everything it can itself and checks what it can't, so a tab asks
// only for what nothing but a person can give: a sign-in, a token, a tick
// in someone else's console.

import type { ComponentType, ReactNode } from "react";
import { Router } from "lucide-react";
import { Link } from "react-router-dom";
import { StatusLine } from "../../components/Section";
import { TabList, TabPanel, Tabs, useTabParam, type TabItem } from "../../components/Tabs";
import PortForward from "./away/PortForward";
import Tailscale from "./away/Tailscale";
import Tunnel from "./away/Tunnel";
import { CloudflareLogo, Road, TailscaleLogo } from "./away/parts";
import {
  AWAY_TABS, awayTab, portStanding, tailscaleStanding, tunnelStanding, useAway, useReach, useTunnel, useVpn,
  type AwayTab, type Standing,
} from "./away/state";
import { SettingsPage } from "./Frame";

type Icon = ComponentType<{ className?: string; "aria-hidden"?: boolean }>;

const METHODS: Record<AwayTab, { name: string; icon: Icon; tint: string; via: string; what: string; good: string; cost: string }> = {
  tailscale: {
    name: "Tailscale",
    icon: TailscaleLogo,
    tint: "text-ink",
    via: "private network",
    what: "Your devices and fog join a private network of your own. The same names work everywhere.",
    good: "Nothing is open to the internet",
    cost: "Needs the Tailscale app on each device",
  },
  tunnel: {
    name: "Cloudflare Tunnel",
    icon: CloudflareLogo,
    tint: "text-[#f38020]",
    via: "Cloudflare",
    what: "Fog connects out to Cloudflare, which carries visitors back in to the names you choose.",
    good: "Works from any device, no app needed",
    cost: "Chosen names are public; traffic passes through Cloudflare",
  },
  port: {
    name: "Port forwarding",
    icon: Router,
    tint: "text-ink",
    via: "your router, port 443",
    what: "Your names point straight at your home, and the router lets port 443 through to fog.",
    good: "Direct, with no one in the middle",
    cost: "Opens your home to the internet; impossible on some ISPs",
  },
};

export default function Away() {
  const [tab, setTab] = useTabParam(AWAY_TABS);
  const vpn = useVpn();
  const tunnel = useTunnel();
  const reach = useReach();
  const away = useAway();
  const standings: Record<AwayTab, Standing> = {
    tailscale: tailscaleStanding(vpn.data, vpn.isError, away.data),
    tunnel: tunnelStanding(tunnel.data, tunnel.isError),
    port: portStanding(reach.data?.status, reach.isError),
  };
  const loaded = !!vpn.data && !!tunnel.data && !!reach.data;
  const working = AWAY_TABS.filter((t) => standings[t].working);
  const needy = AWAY_TABS.filter((t) => standings[t].tone === "warn");

  const items: TabItem<AwayTab>[] = AWAY_TABS.map((t) => ({ id: t, label: METHODS[t].name, icon: METHODS[t].icon }));

  return (
    <SettingsPage
      description="Three ways to reach fog and your apps when you're not at home. One is enough, and they can run side by side."
      status={
        !loaded ? (
          <StatusLine>Checking each way in…</StatusLine>
        ) : working.length > 0 ? (
          <StatusLine tone={needy.length > 0 ? "warn" : "ok"}>
            Reachable from away by {list(working.map((t) => METHODS[t].name))}
            {needy.length > 0 && <>. {list(needy.map((t) => METHODS[t].name))} need{needy.length === 1 ? "s" : ""} attention</>}.
          </StatusLine>
        ) : needy.length > 0 ? (
          <StatusLine tone="warn">Not reachable from away yet. {list(needy.map((t) => METHODS[t].name))} {needy.length === 1 ? "is" : "are"} part-way set up.</StatusLine>
        ) : (
          <StatusLine>Fog answers at home only. Pick one of the three to reach it from away.</StatusLine>
        )
      }
    >
      <div className="grid gap-3 md:grid-cols-3">
        {AWAY_TABS.map((t) => (
          <MethodCard key={t} id={t} active={t === tab} standing={standings[t]} />
        ))}
      </div>

      <Tabs value={tab} onChange={setTab} className="space-y-8">
        <TabList items={items} label="Ways to reach fog from away" variant="underline" />
        <TabPanel value="tailscale"><Tailscale /></TabPanel>
        <TabPanel value="tunnel"><Tunnel /></TabPanel>
        <TabPanel value="port"><PortForward /></TabPanel>
      </Tabs>
    </SettingsPage>
  );
}

function list(names: string[]) {
  return names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

// One way in, at a glance: its mark, the road a visit takes, what it gives
// and what it costs, and how it stands now. A card is a link to its tab.
function MethodCard({ id, active, standing }: { id: AwayTab; active: boolean; standing: Standing }) {
  const m = METHODS[id];
  const pill =
    standing.tone === "ok" ? "border-accent/30 bg-accent/10 text-accent"
      : standing.tone === "warn" ? "border-warn/40 bg-warn/10 text-warn"
        : "border-edge text-ink-muted";
  return (
    <Link
      to={awayTab(id)}
      replace
      aria-current={active ? "true" : undefined}
      className={`flex flex-col gap-3 rounded-lg border p-4 text-left transition-colors ${active ? "border-accent/50 bg-accent/5" : "border-edge hover:border-edge-hover hover:bg-hover"}`}
    >
      <span className="flex items-center gap-3">
        <span className={`flex size-10 shrink-0 items-center justify-center rounded-md border border-edge bg-veil ${m.tint}`}>
          <m.icon className="size-5" aria-hidden />
        </span>
        <span className="flex min-w-0 flex-col items-start gap-1">
          <span className="text-sm font-semibold text-ink">{m.name}</span>
          <span className={`rounded-full border px-2 py-px text-xs ${pill}`}>{standing.short}</span>
        </span>
      </span>
      <Road via={<><m.icon className="size-3" aria-hidden />{m.via}</>} />
      <span className="text-sm text-ink-muted">{m.what}</span>
      <span className="mt-auto space-y-1 text-xs">
        <Fact mark="+">{m.good}</Fact>
        <Fact mark="−">{m.cost}</Fact>
      </span>
    </Link>
  );
}

function Fact({ mark, children }: { mark: string; children: ReactNode }) {
  return (
    <span className="flex gap-1.5 text-ink-muted">
      <span className={`w-3 shrink-0 text-center ${mark === "+" ? "text-accent" : ""}`} aria-hidden>{mark}</span>
      <span>{children}</span>
    </span>
  );
}
