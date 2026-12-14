// First-run setup: one question to a screen, in a card that never moves,
// with fog itself beside it filling in as each is answered
// (docs/setup.md).
//
// The name and the account come first, and until there is an account
// nothing is kept. From then on the server holds where this has got to
// (GET /api/setup/guide), so a closed tab, another browser, or the USB
// installer's hand-off all pick up at the right screen. What is chosen
// installs behind the screens that follow: the line under the card says
// how far along it is.

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router-dom";
import { get, post, put, type CatalogResponse, type OffsiteTargetsResponse, type SetupGuide, type SetupStatus } from "../../api";
import { ErrorLine, LoadError, Loading, errorText } from "../../components/Async";
import Logo from "../../components/Logo";
import { paths } from "../../lib/paths";
import { useAction } from "../../lib/useAction";
import { useApps } from "../../lib/useApps";
import { useCapacity } from "../../lib/useCapacity";
import { catalogQuery, domainStatusKey, meQuery, personMeQuery, settingsQuery, setupStatusQuery, systemQuery } from "../../queries";
import { useTheme } from "../../theme";
import type { DomainStatus } from "../settings/Domain";
import { offsiteKey } from "../settings/Offsite";
import { Extras, Uses } from "./apps";
import { appsOf, entriesOf, installRequest, previewApps, type AiChoice } from "./choices";
import { Account, Docker, Domain, Look, Name } from "./first";
import { Offsite, Ready, Recovery } from "./last";
import { Back } from "./parts";
import { Passkey, atFog, useCarriedLook } from "./passkey";
import Preview from "./Preview";
import Restore from "./Restore";

const SCREENS = ["name", "account", "look", "domain", "uses", "extras", "recovery", "offsite", "passkey", "ready"] as const;
type ScreenId = (typeof SCREENS)[number];

const guideKey = ["setup-guide"] as const;

// Whether each catalog has been fetched, or has said why it can't be.
const settled = (c: CatalogResponse) =>
  c.packs.length > 0 || c.catalogs.every((k) => !!k.error || (!!k.syncedAt && !k.syncedAt.startsWith("0001")));

// Going back is for an answer that can still be changed: not past the
// account once it exists, nor past apps that are already installing.
const BACK: Partial<Record<ScreenId, ScreenId>> = { account: "name", domain: "look", uses: "domain" };

export default function Setup() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { theme } = useTheme();
  useCarriedLook();
  const started = useQuery(setupStatusQuery).data?.needsSetup === false;

  const guide = useQuery({
    queryKey: guideKey,
    queryFn: () => get<SetupGuide>("/api/setup/guide"),
    enabled: started,
    // Quick while apps go in, since the line under the card is counting.
    refetchInterval: (q) => (q.state.data?.progress.some((p) => p.state === "waiting" || p.state === "installing") ? 2000 : 15_000),
  });
  const catalog = useQuery({ ...catalogQuery, enabled: started, refetchInterval: (q) => (q.state.data && settled(q.state.data) ? false : 3000) });
  const settings = useQuery({ ...settingsQuery, enabled: started });
  const me = useQuery({ ...meQuery, enabled: started });
  const signIn = useQuery({ ...personMeQuery, enabled: started });
  const system = useQuery({ ...systemQuery, enabled: started });
  const capacity = useCapacity({ enabled: started });
  const apps = useApps({ enabled: started, refetchInterval: 5000 });

  // Answers not yet kept anywhere else; undefined is "as the server has it".
  const [moved, setMoved] = useState<ScreenId>();
  const [name, setName] = useState<string>();
  const [handle, setHandle] = useState<string>();
  const [domain, setDomain] = useState<string>();
  const [packs, setPacks] = useState<string[]>();
  const [ai, setAi] = useState<AiChoice>({ key: "" });
  const [restoring, setRestoring] = useState(false);
  const [noDocker, setNoDocker] = useState(false);
  const [noDomain, setNoDomain] = useState(false);
  const [domainError, setDomainError] = useState("");
  const { run, busy, error, setError } = useAction();

  const cat = catalog.data;
  const savedDomain = settings.data?.base_domain ?? "";
  const serverName = (name ?? settings.data?.server_name ?? "").trim();
  const domainNow = (domain ?? savedDomain).trim().toLowerCase();
  const chosen = packs ?? guide.data?.packs ?? [];
  const progress = guide.data?.progress ?? [];
  const installed = progress.map((p) => p.name);

  const domainStatus = useQuery({
    queryKey: domainStatusKey,
    queryFn: () => get<DomainStatus>("/api/domain/status"),
    enabled: started && savedDomain !== "",
    refetchInterval: (q) => (q.state.data?.httpsOk ? false : 5000),
  });
  const offsite = useQuery({ queryKey: offsiteKey, queryFn: () => get<OffsiteTargetsResponse>("/api/offsite/targets"), enabled: started });

  // A screen with nothing to offer isn't shown: a fog whose catalogs name
  // no uses asks about none. A new server is still fetching its catalogs,
  // and until they have settled one of them might.
  // A passkey is for an address, so without a domain there is none to make.
  const storeReady = !!cat && settled(cat);
  const hasPasskey = signIn.data?.credentials.some((c) => c.kind === "passkey") === true;
  const shown = SCREENS.filter((s) => {
    if (s === "passkey") return savedDomain !== "" && !hasPasskey;
    return !storeReady || (s !== "uses" && s !== "extras") || cat.packs.some((p) => !!p.extra === (s === "extras"));
  });
  const left = moved ?? (started ? ((guide.data?.screen as ScreenId | undefined) ?? "look") : "name");
  const at = shown.includes(left) ? left : shown[shown.findIndex((s) => SCREENS.indexOf(s) > SCREENS.indexOf(left))];

  const go = (to: ScreenId, keep?: string[]) => {
    setMoved(to);
    setError("");
    if (!started && to !== "look") return;
    // Where to pick up, should this tab close. Not worth stopping for: at
    // worst a screen is asked again.
    put("/api/setup/guide", { screen: to, ...(keep ? { packs: keep } : {}) }).catch(() => {});
  };
  const next = () => go(shown[shown.indexOf(at) + 1]);

  const install = () =>
    run(async () => {
      if (cat && appsOf(cat.packs, chosen).some((id) => !installed.includes(id))) {
        await post("/api/setup/guide/install", installRequest(cat, chosen, installed, ai));
        setAi((a) => ({ ...a, key: "" }));
        await qc.invalidateQueries({ queryKey: guideKey });
      }
      setPacks(undefined);
      qc.setQueryData<SetupGuide>(guideKey, (g) => g && { ...g, packs: chosen });
      go(shown[shown.indexOf(at) + 1], chosen);
    }, "Couldn't start installing");

  const finish = () =>
    run(async () => {
      await post("/api/setup/guide/finish");
      await qc.invalidateQueries({ queryKey: settingsQuery.queryKey });
      qc.setQueryData<SetupStatus>(setupStatusQuery.queryKey, (s) => s && { ...s, guide: false });
      navigate(paths.home, { replace: true });
    }, "Couldn't finish setup");

  const toggle = (id: string) => setPacks(chosen.includes(id) ? chosen.filter((p) => p !== id) : [...chosen, id]);
  const appsProps = { chosen, installed, onToggle: toggle, memTotal: capacity.data?.host.memTotal, busy, error, onNext: install };
  const needsDocker = system.data?.docker.available === false && !noDocker && (at === "domain" || at === "uses" || at === "extras");

  function screen() {
    if (restoring) return <Restore />;
    if (started && guide.isError) return <LoadError label="Couldn't pick setup up where it was." error={guide.error} onRetry={() => guide.refetch()} />;
    if (started && (!guide.data || !settings.data)) return <Loading label="Picking up where you left off…" />;
    if (needsDocker) return <Docker onSkip={() => setNoDocker(true)} />;
    if ((at === "uses" || at === "extras" || at === "ready") && !storeReady) {
      return catalog.isError
        ? <LoadError label="Couldn't load the app store." error={catalog.error} onRetry={() => catalog.refetch()} />
        : <Loading label="Fetching the app store…" />;
    }
    switch (at) {
      case "name": return <Name value={name ?? ""} onChange={setName} onNext={next} onRestore={() => setRestoring(true)} />;
      case "account": return <Account serverName={serverName} handle={handle ?? ""} onHandle={setHandle} onDone={() => go("look")} />;
      case "look": return <Look onNext={next} />;
      case "domain": return (
        <Domain without={noDomain} onWithout={setNoDomain} cat={cat} domain={domain ?? savedDomain} onDomain={setDomain} saved={savedDomain} tokenSaved={domainStatus.data?.tokenSaved ?? false} onNext={next}
          onApplying={(work) => { setDomainError(""); work.then(() => qc.invalidateQueries({ queryKey: domainStatusKey }), (e) => setDomainError(errorText(e, "the proxy didn't start"))); }} />
      );
      case "uses": return <Uses cat={cat!} {...appsProps} />;
      case "extras": return <Extras cat={cat!} {...appsProps} ai={ai} onAi={setAi} domain={savedDomain} />;
      case "recovery": return <Recovery onNext={next} />;
      case "offsite": return <Offsite onNext={next} />;
      case "passkey": return (
        <Passkey domain={savedDomain} working={domainStatus.data?.httpsOk === true || atFog(savedDomain)} failed={domainError !== ""} onNext={next}
          onMade={() => { go("ready"); void qc.invalidateQueries({ queryKey: personMeQuery.queryKey }); }} />
      );
      case "ready": return <Ready noDomain={savedDomain === ""} passkeyPage={savedDomain !== "" && signIn.data && !hasPasskey ? `https://fog.${savedDomain}${paths.settings("access/signin")}` : undefined} name={serverName} cat={cat!} guide={guide.data!} apps={apps.data ?? []} onFinish={finish} busy={busy} error={error} />;
    }
  }

  const back = restoring ? () => setRestoring(false) : at === "domain" && noDomain ? () => setNoDomain(false) : BACK[at] && !(at === "uses" && installed.length > 0) ? () => go(BACK[at]!) : undefined;
  const steps = shown.filter((s) => s !== "ready");
  const showDomain = SCREENS.indexOf(at) >= SCREENS.indexOf("domain") && domainNow !== "";

  return (
    <div className={`flex min-h-dvh flex-col md:h-dvh ${theme === "dark" ? "bg-[color-mix(in_oklab,var(--color-fog-950)_88%,black)]" : "bg-[color-mix(in_oklab,var(--color-fog-950)_97%,black)]"}`}>
      <header className="flex shrink-0 items-center gap-2.5 px-5 pb-2 pt-4 md:px-8 md:pb-3 md:pt-6">
        <Logo className="h-[22px]" />
        <span className="truncate text-[17px] font-semibold text-ink">{(at !== "name" && serverName) || "fog"}</span>
        <span role="img" aria-label={at === "ready" ? "Setup finished" : `Step ${steps.indexOf(at) + 1} of ${steps.length}`} className="ml-auto flex gap-[5px]">
          {steps.map((s) => (
            <span key={s} className={`h-[3px] w-5 rounded-full transition-colors ${SCREENS.indexOf(s) <= SCREENS.indexOf(at) ? "bg-accent" : "bg-fog-700"}`} />
          ))}
        </span>
      </header>
      <main className="flex min-h-0 flex-1 flex-col px-5 pb-4 md:items-center md:justify-center md:px-6 md:pb-5">
        <div className="flex w-full flex-1 flex-col md:grid md:h-[min(640px,calc(100dvh-124px))] md:max-w-[1140px] md:flex-none md:grid-cols-[46%_minmax(0,1fr)] md:grid-rows-[minmax(0,1fr)] md:overflow-hidden md:rounded-2xl md:border md:border-hair md:bg-veil">
          {/* It scrolls only if something unforeseen (a long error, large
              type) won't fit: the button must always be reachable. */}
          <div className={`relative flex min-h-0 min-w-0 flex-1 flex-col md:overflow-y-auto md:px-[52px] md:pb-6 md:pt-14 md:[@media(max-height:780px)]:pb-4 md:[@media(max-height:780px)]:pt-9 max-lg:md:px-10 md:[@media(max-height:740px)]:pt-6 ${back ? "pt-9" : "pt-5"}`}>
            {back && <Back onClick={back} />}
            {screen()}
          </div>
          <Preview
            name={serverName} address={showDomain ? `fog.${domainNow}` : window.location.host} secure={showDomain}
            handle={handle ?? me.data?.handle ?? ""}
            apps={cat ? previewApps(entriesOf(cat, [...new Set([...installed, ...appsOf(cat.packs, chosen)])]), progress) : []}
            zoom={at === "name" || at === "domain" ? "top" : at === "account" || at === "passkey" ? "me" : "all"}
            point={at === "name" ? "name" : at === "domain" ? "address" : at === "account" || at === "passkey" ? "me" : undefined}
          />
        </div>
        <Doing
          cat={cat} guide={guide.data} finished={at === "ready"}
          domain={savedDomain} domainOk={domainStatus.data?.httpsOk === true} domainError={domainError}
          offsite={(offsite.data?.targets.length ?? 0) > 0}
        />
      </main>
      {domainError && <div className="px-5 pb-4 text-center"><ErrorLine error={`${savedDomain} isn't set up yet: ${domainError}. Settings › Network has the rest.`} className="text-hint text-warn" /></div>}
    </div>
  );
}

// What fog is doing while the questions go on, in one quiet line under the
// card, and on the last screen what it did.
function Doing({ cat, guide, finished, domain, domainOk, domainError, offsite }: {
  cat?: CatalogResponse;
  guide?: SetupGuide;
  finished: boolean;
  domain: string;
  domainOk: boolean;
  domainError: string;
  offsite: boolean;
}) {
  const progress = guide?.progress ?? [];
  const title = (id: string) => cat?.entries.find((e) => e.id === id)?.title ?? id;
  const count = (state: SetupGuide["progress"][number]["state"]) => progress.filter((p) => p.state === state).length;
  const now = progress.find((p) => p.state === "installing");
  const going = !!now || count("waiting") > 0;
  const ran = count("running");
  const queued = progress.length - count("review");
  const said: string[] = [];

  if (going) {
    said.push(now ? `Installing ${title(now.name)}… ${ran + count("failed") + 1} of ${queued}` : "Getting your apps ready…");
  } else if (ran > 0) {
    said.push(`${ran === 1 ? "1 app" : `${ran} apps`} installed`);
  }
  if (!going && count("failed") > 0) said.push(`${count("failed")} couldn't install`);
  if (domain && !domainError) {
    if (domainOk) { if (finished || !going) said.push(`${domain} is set up`); }
    else if (!going) said.push(`Setting up ${domain}…`);
  }
  if (offsite && (finished || !going)) said.push("Offsite backups on");

  return (
    <p aria-live="polite" className="mt-3 min-h-5 shrink-0 text-center text-hint text-ink-muted md:mt-4">
      {said.join("  ·  ")}
    </p>
  );
}
