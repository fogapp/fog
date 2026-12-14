// The first screens: the server's name, the account, how it looks, Docker
// when the machine has none, and the domain.

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { post, put, type CatalogResponse, type SetupStatus } from "../../api";
import { ErrorLine } from "../../components/Async";
import DockerInstall from "../../components/DockerInstall";
import { useAction } from "../../lib/useAction";
import { catalogQuery, domainStatusKey, meQuery, settingsQuery, setupStatusQuery, systemQuery } from "../../queries";
import { useTheme, type ThemePref } from "../../theme";
import { THEMES } from "../../themes.generated";
import type { CheckResult } from "../settings/Domain";
import { Actions, Choice, Head, TextField, sentence, textLink } from "./parts";

export function Name({ value, onChange, onNext, onRestore }: {
  value: string;
  onChange: (v: string) => void;
  onNext: () => void;
  onRestore: () => void;
}) {
  return (
    <Screen onSubmit={onNext}>
      <Head title="Name your server">It's the name on your browser tab, so you can tell this fog from any other.</Head>
      <TextField label="Server name" value={value} onChange={(e) => onChange(e.target.value)} placeholder="attic" maxLength={100} autoFocus />
      <Actions label="Continue" />
      <p className="text-hint text-ink-muted">
        Moving or rebuilding a server?{" "}
        <button type="button" onClick={onRestore} className={textLink}>Restore from a backup</button>
      </p>
    </Screen>
  );
}

export function Account({ serverName, handle, onHandle, onDone }: {
  serverName: string;
  handle: string;
  onHandle: (v: string) => void;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState(false);
  const { run, busy, error } = useAction();
  const create = () =>
    run(async () => {
      await post("/api/setup", { username: handle, password, serverName });
      // Signed in now (the answer set the cookie). Who we are is read before
      // setup is called done, so the page never passes through signed-out.
      await qc.fetchQuery({ ...meQuery, staleTime: 0 });
      await qc.fetchQuery({ ...settingsQuery, staleTime: 0 });
      onDone();
      qc.setQueryData<SetupStatus>(setupStatusQuery.queryKey, (s) => s && { ...s, needsSetup: false, guide: true });
    }, "Couldn't create the account");
  return (
    <Screen onSubmit={create}>
      <Head title="Create your account">You'll run the server with it, and sign in to your apps.</Head>
      {/* A handle: what everyone on this fog signs in with and is seen as,
          so it answers the same rules theirs do. */}
      <TextField label="Handle" value={handle} onChange={(e) => onHandle(e.target.value.toLowerCase())} placeholder="sam" autoComplete="username" autoFocus required
        hint="Lowercase letters, digits, '.', '_' or '-'." />
      <Secret label="Password" value={password} onChange={setPassword} shown={shown} onShow={() => setShown(!shown)} autoComplete="new-password" hint="At least 10 characters." />
      <ErrorLine error={error} />
      <Actions label="Continue" busy={busy && "Creating…"} disabled={!handle || !password} />
    </Screen>
  );
}

const MODES: { id: ThemePref; label: string }[] = [
  { id: "light", label: "Light" },
  { id: "dark", label: "Dark" },
  { id: "system", label: "Match device" },
];

export function Look({ onNext }: { onNext: () => void }) {
  const { pref, theme, look, palettes, setTheme, setPalette } = useTheme();
  const current = THEMES.find((t) => t.id === palettes[look]);
  return (
    <Screen onSubmit={onNext}>
      <Head title="Choose how it looks">Everyone can pick their own later.</Head>
      <Choice label="Mode" options={MODES} value={pref} onChange={setTheme} fit />
      <div>
        <div role="radiogroup" aria-label="Palette" className="grid grid-cols-8 gap-2">
          {THEMES.map((t) => {
            const on = t.id === palettes[look];
            return (
              <button key={t.id} type="button" role="radio" aria-checked={on} aria-label={t.name} title={t.name} onClick={() => setPalette(look, t.id)}
                data-theme={theme} data-palette={t.id}
                className={`grid h-11 place-items-center rounded-[9px] border border-edge bg-fog-950 ${on ? "outline-2 outline-offset-2 outline-accent" : ""}`}>
                <span className="size-[15px] rounded-full bg-accent" />
              </button>
            );
          })}
        </div>
        <p className="mt-3 text-hint text-ink-muted">{current?.name}</p>
      </div>
      <Actions label="Continue" />
    </Screen>
  );
}

// Shown only on a machine without Docker: everything after it needs it.
export function Docker({ onSkip }: { onSkip: () => void }) {
  const system = useQuery(systemQuery);
  return (
    <Screen onSubmit={onSkip}>
      <Head title="Install Docker">Fog runs every app in a container, and Docker is what runs those.</Head>
      <div className="space-y-3">
        <DockerInstall buttonClassName="h-11 rounded-lg bg-accent px-5 text-[15px] font-semibold text-accent-on hover:bg-accent-hover" />
      </div>
      {!system.data?.docker.available && (
        <button type="submit" className={`self-start text-sm ${textLink}`}>Carry on without it</button>
      )}
    </Screen>
  );
}

// Everything between a name and an address that works: check the token and
// the zone, point the name here, start the proxy. The first two are quick
// and say what's wrong while it can still be put right; the proxy, and the
// certificate after it, take minutes, so onApplying has them carry on
// behind the next screens.
export function Domain({ without, onWithout, cat, domain, onDomain, saved, tokenSaved, onNext, onApplying }: {
  /** Asked to go on without one, and being told what that means. */
  without: boolean;
  onWithout: (v: boolean) => void;
  /** The app store, once it has loaded: which apps need a domain. */
  cat?: CatalogResponse;
  domain: string;
  onDomain: (v: string) => void;
  /** The domain fog already has, if any. */
  saved: string;
  tokenSaved: boolean;
  onNext: () => void;
  onApplying: (work: Promise<unknown>) => void;
}) {
  const qc = useQueryClient();
  const [token, setToken] = useState("");
  const [tried, setTried] = useState(false);
  const { run, busy, error } = useAction();
  const name = domain.trim().toLowerCase();

  const setUp = () =>
    run(async () => {
      setTried(true);
      const check = await post<CheckResult>("/api/domain/check", { domain: name, token });
      const wrong = problemWith(check);
      if (wrong) throw new Error(wrong);
      await post("/api/domain/dns");
      setTried(false);
      onApplying(post("/api/domain/apply"));
      await qc.invalidateQueries({ queryKey: settingsQuery.queryKey });
      void qc.invalidateQueries({ queryKey: domainStatusKey });
      // Which apps can be installed goes by whether there is a domain.
      void qc.invalidateQueries({ queryKey: catalogQuery.queryKey });
      onNext();
    }, "Couldn't set the domain up");
  // The check saves the name it was given. Skipping after one that failed
  // puts back what fog had, so it isn't left answering to a name that
  // leads nowhere.
  const skip = () =>
    run(async () => {
      if (tried) {
        await put("/api/settings", { base_domain: saved });
        void qc.invalidateQueries({ queryKey: catalogQuery.queryKey });
      }
      onDomain(saved);
      onNext();
    }, "Couldn't skip this");

  if (without) {
    const need = (cat?.entries ?? []).filter((e) => e.needsDomain).map((e) => e.title);
    return (
      <Screen onSubmit={() => onWithout(false)}>
        <Head title="Carry on without a domain?">You can add one later, under Settings › Network. Until then:</Head>
        <ul className="list-disc space-y-2 pl-5 text-[15px] leading-normal text-ink marker:text-ink-faint">
          <li>{need.length > 0 ? `You can't install ${sentence(need)}.` : "Some apps can't be installed."}</li>
          <li>Each app has its own sign-in, instead of one for all of them.</li>
          <li>Addresses are numbers, like {window.location.host}.</li>
        </ul>
        <ErrorLine error={error} />
        <Actions label="Add a domain" onSkip={skip} skip="Carry on without" />
      </Screen>
    );
  }

  return (
    <Screen onSubmit={setUp}>
      <Head title="Use your own domain">Each app gets a secure address, and one passkey opens all of them.</Head>
      <TextField label="Domain" value={domain} onChange={(e) => onDomain(e.target.value)} placeholder="example.com" autoFocus />
      <TextField label="Cloudflare API token" type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)}
        placeholder={tokenSaved ? "Saved. Paste another to replace it." : ""}
        hint={<>
          Get a domain from{" "}
          <a href="https://domains.cloudflare.com" target="_blank" rel="noreferrer" className={textLink}>Cloudflare</a>, then make a{" "}
          <a href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noreferrer" className={textLink}>token</a>{" "}
          from its “Edit zone DNS” template.
        </>} />
      <ErrorLine error={error} />
      <Actions label="Continue" busy={busy && "Checking…"} disabled={!name || (!token.trim() && !tokenSaved)} onSkip={saved ? skip : () => onWithout(true)} skip={saved ? undefined : "I don't have one yet"} />
    </Screen>
  );
}

function problemWith(c: CheckResult): string {
  if (!c.tokenValid) return `Cloudflare didn't take that token: ${c.tokenError ?? "no reason given"}`;
  if (!c.zoneFound) return c.zoneError ?? `${c.domain} isn't in that Cloudflare account`;
  if (!c.zoneActive) return `${c.domain} isn't active on Cloudflare yet. Set its nameservers to ${c.nameServers?.join(" and ") ?? "Cloudflare's"} where you bought it, then try again.`;
  if (c.conflicts?.length) return c.conflicts.join(" ");
  if (c.port80 && !c.port80.ok) return `Something else on this machine is using port 80: ${c.port80.detail}`;
  if (c.port443 && !c.port443.ok) return `Something else on this machine is using port 443: ${c.port443.detail}`;
  return "";
}

export function Screen({ onSubmit, children }: { onSubmit: () => unknown; children: React.ReactNode }) {
  return (
    <form onSubmit={(e) => { e.preventDefault(); void onSubmit(); }} className="flex min-h-0 flex-1 flex-col gap-4 md:gap-5 [@media(max-height:780px)]:gap-3.5">
      {children}
    </form>
  );
}

// A password field that can be read back.
export function Secret({ label, value, onChange, shown, onShow, hint, autoComplete }: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  shown: boolean;
  onShow: () => void;
  hint?: string;
  autoComplete?: string;
}) {
  return (
    <div className="relative">
      <TextField label={label} type={shown ? "text" : "password"} value={value} onChange={(e) => onChange(e.target.value)} hint={hint} autoComplete={autoComplete} required />
      <button type="button" onClick={onShow} className="absolute right-1 top-[29px] h-9 rounded-md px-3 text-sm font-medium text-ink-muted hover:bg-hover hover:text-ink">
        {shown ? "Hide" : "Show"}
      </button>
    </div>
  );
}
