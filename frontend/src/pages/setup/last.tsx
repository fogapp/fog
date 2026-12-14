// The last screens, filled in while the apps install: the recovery
// passphrase, the offsite copy, and what is left for a person to do.

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Globe, KeyRound } from "lucide-react";
import { get, post, put, type AppStatus, type CatalogResponse, type OffsiteSaved, type SetupGuide } from "../../api";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import AppIcon from "../../components/AppIcon";
import CopyButton from "../../components/CopyButton";
import { suggestBucket } from "../../lib/offsite";
import { paths } from "../../lib/paths";
import { useAction } from "../../lib/useAction";
import { settingsQuery } from "../../queries";
import { offsiteKey } from "../settings/Offsite";
import { Screen, Secret } from "./first";
import { Actions, Choice, Head, ScrollBox, TextField, Tick, textLink } from "./parts";

// Mirrors the server's rule (backup.CheckKitPassphrase).
const PASSPHRASE_MIN = 12;

export function Recovery({ onNext }: { onNext: () => void }) {
  const qc = useQueryClient();
  const [custom, setCustom] = useState<string | null>(null);
  const [shown, setShown] = useState(false);
  const { run, busy, error, setError } = useAction();
  // Made once and kept for as long as this screen is up, so what was
  // copied is what gets saved.
  const made = useQuery({
    queryKey: ["setup-passphrase"],
    queryFn: () => get<{ passphrase: string }>("/api/setup/guide/passphrase"),
    staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });
  const passphrase = custom ?? made.data?.passphrase ?? "";
  const save = () => {
    if (passphrase.length < PASSPHRASE_MIN) {
      setError(`Use at least ${PASSPHRASE_MIN} characters`);
      return;
    }
    return run(async () => {
      await put("/api/settings", { recovery_kit_passphrase: passphrase });
      await qc.invalidateQueries({ queryKey: settingsQuery.queryKey });
      onNext();
    }, "Couldn't save the passphrase");
  };
  return (
    <Screen onSubmit={save}>
      <Head title="Save your recovery passphrase">
        If this machine ever fails, this and a backup bring everything back. Fog can't recover it for you, so keep it somewhere else.
      </Head>
      {custom !== null ? (
        <Secret label="Passphrase" value={custom} onChange={setCustom} shown={shown} onShow={() => setShown(!shown)} autoComplete="new-password" hint={`At least ${PASSPHRASE_MIN} characters.`} />
      ) : made.isError ? (
        <LoadError label="Couldn't make up a passphrase." error={made.error} onRetry={() => made.refetch()} />
      ) : !made.data ? (
        <Loading label="Making up a passphrase…" />
      ) : (
        <div className="flex flex-col items-start gap-4 rounded-[10px] border border-hair bg-fog-950 p-4 md:px-[22px] md:py-5">
          <p className="select-all text-balance font-mono text-[22px] leading-[1.4] text-ink md:text-[25px]">{made.data.passphrase}</p>
          <CopyButton text={made.data.passphrase} />
        </div>
      )}
      <ErrorLine error={error} />
      <Actions label={custom !== null ? "Save" : "I've saved it"} busy={busy && "Saving…"} disabled={!passphrase} />
      <button type="button" onClick={() => { setCustom(custom === null ? "" : null); setError(""); }} className={`self-start text-sm ${textLink}`}>
        {custom === null ? "Set a custom passphrase" : "Use a generated passphrase"}
      </button>
    </Screen>
  );
}

type Place = "b2" | "r2" | "s3";
const PLACES: { id: Place; label: string }[] = [
  { id: "b2", label: "Backblaze B2" },
  { id: "r2", label: "Cloudflare R2" },
  { id: "s3", label: "Other S3" },
];

export function Offsite({ onNext }: { onNext: () => void }) {
  const qc = useQueryClient();
  const [place, setPlace] = useState<Place>("b2");
  const [f, setF] = useState({ keyId: "", secret: "", account: "", bucket: "", endpoint: "", region: "" });
  const [lock, setLock] = useState(true);
  // Kept across attempts: one that failed part way finds the bucket it made.
  const [bucket] = useState(suggestBucket);
  const { run, busy, error, setError } = useAction();
  const field = (k: keyof typeof f) => ({ value: f[k], onChange: (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value }), autoComplete: "off" });
  const ready = f.keyId && f.secret && (place === "b2" || (f.bucket && (place === "r2" ? f.account : f.endpoint)));

  const turnOn = () =>
    run(async () => {
      if (place === "b2") {
        await post<OffsiteSaved>("/api/offsite/b2/setup", { name: "backblaze", keyId: f.keyId, secret: f.secret, bucket, prefix: "", objectLock: lock, pricePerTb: 6.95 });
      } else {
        const r2 = place === "r2";
        await post<OffsiteSaved>("/api/offsite/targets", {
          name: r2 ? "cloudflare" : "offsite", provider: place, bucket: f.bucket, prefix: "", keyId: f.keyId, secret: f.secret,
          endpoint: r2 ? `https://${f.account.trim()}.r2.cloudflarestorage.com` : f.endpoint,
          region: r2 ? "auto" : f.region,
          // Amazon wants the bucket in the host name; everyone else in the path.
          pathStyle: r2 || !f.endpoint.includes("amazonaws.com"),
          pricePerTb: r2 ? 15 : 23,
        });
      }
      await qc.invalidateQueries({ queryKey: offsiteKey });
      onNext();
    }, "Couldn't turn offsite backups on");

  return (
    <Screen onSubmit={turnOn}>
      <Head title="Keep a copy offsite">Fog encrypts every backup with your recovery passphrase, then uploads it.</Head>
      <Choice label="Where to keep it" options={PLACES} value={place}
        onChange={(p) => { setPlace(p); setF({ ...f, keyId: "", secret: "", bucket: "" }); setError(""); }} />
      {place === "b2" && (
        <>
          <TextField label="Master key ID" {...field("keyId")} />
          <TextField label="Master application key" type="password" {...field("secret")}
            hint={<>
              Used once, to make a private bucket and a key that can't delete backups. Fog doesn't keep it.{" "}
              <a href="https://secure.backblaze.com/app_keys.htm" target="_blank" rel="noreferrer" className={textLink}>Where to find it</a>
            </>} />
          <button type="button" role="checkbox" aria-checked={lock} onClick={() => setLock(!lock)} className="flex shrink-0 gap-3 text-left">
            <span className="pt-0.5"><Tick on={lock} /></span>
            <span>
              <span className="block text-sm font-medium text-ink">Lock backups against deletion</span>
              <span className="block text-hint leading-[1.4] text-ink-muted">For three weeks each, even from you. This can't be undone for the bucket.</span>
            </span>
          </button>
        </>
      )}
      {place === "r2" && (
        <>
          <div className="grid grid-cols-2 gap-3">
            <TextField label="Account ID" {...field("account")} />
            <TextField label="Bucket" {...field("bucket")} />
          </div>
          <TextField label="Access key ID" {...field("keyId")} />
          <TextField label="Secret access key" type="password" {...field("secret")} hint="R2 can't lock backups, so whoever has this key could delete them." />
        </>
      )}
      {place === "s3" && (
        <>
          <TextField label="Endpoint" placeholder="https://s3.us-east-1.amazonaws.com" {...field("endpoint")} />
          <div className="grid grid-cols-2 gap-3">
            <TextField label="Region" placeholder="us-east-1" {...field("region")} />
            <TextField label="Bucket" {...field("bucket")} />
            <TextField label="Key ID" {...field("keyId")} />
            <TextField label="Secret" type="password" {...field("secret")} />
          </div>
        </>
      )}
      <ErrorLine error={error} />
      <Actions label="Turn on" busy={busy && "Checking…"} disabled={!ready} onSkip={onNext} />
    </Screen>
  );
}

// One thing left for a person, and where it is done.
interface Left {
  id: string;
  what: string;
  href: string;
  urgent?: boolean;
}

function whatsLeft(cat: CatalogResponse, guide: SetupGuide, apps: AppStatus[]): Left[] {
  const out: Left[] = [];
  for (const id of guide.apps ?? []) {
    const state = guide.progress.find((p) => p.name === id)?.state;
    if (!state) continue; // removed since
    if (state === "review") out.push({ id, what: "Read what it runs, then approve it", href: paths.app(id), urgent: true });
    else if (state === "failed") out.push({ id, what: "Couldn't install. See why", href: paths.app(id), urgent: true });
    else {
      let what = cat.firstSteps[id];
      if (cat.packs.some((p) => p.keyApps?.length && p.apps.includes(id)) && guide.ai !== "local") {
        what = !guide.ai ? "Choose a provider" : guide.aiKey ? "" : `Add your ${guide.ai === "anthropic" ? "Anthropic" : "OpenRouter"} key`;
      }
      if (what) out.push({ id, what, href: addressOf(apps.find((a) => a.name === id), state === "running") ?? paths.app(id) });
    }
  }
  return out.sort((a, b) => Number(!!b.urgent) - Number(!!a.urgent));
}

// Where the app itself answers: on the domain when there is one, else on
// this machine's own port. Nowhere until it runs.
function addressOf(a: AppStatus | undefined, running: boolean): string | undefined {
  if (!a || !running) return undefined;
  if (a.hosts?.length) return `https://${a.hosts[0]}`;
  return a.hostPort ? `http://${window.location.hostname}:${a.hostPort}` : undefined;
}

function LeftRow({ href, icon, title, what, urgent }: { href: string; icon: React.ReactNode; title: string; what: string; urgent?: boolean }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className="flex min-h-[58px] items-center gap-3 px-3.5 py-1.5 outline-none transition-colors hover:bg-hover focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent">
      <span className="grid size-7 shrink-0 place-items-center text-ink-muted">{icon}</span>
      <span className="min-w-0 flex-1">
        <span className="block text-[15px] font-semibold leading-[1.35] text-ink">{title}</span>
        <span className={`block text-hint leading-[1.35] ${urgent ? "text-warn" : "text-ink-muted"}`}>{what}</span>
      </span>
      <ChevronRight className="size-4 shrink-0 text-ink-faint" />
    </a>
  );
}

export function Ready({ noDomain, passkeyPage, name, cat, guide, apps, onFinish, busy, error }: {
  name: string;
  cat: CatalogResponse;
  guide: SetupGuide;
  apps: AppStatus[];
  /** Where to make a passkey, when there is a domain for one and none was made. */
  passkeyPage?: string;
  noDomain: boolean;
  onFinish: () => void;
  busy: boolean;
  error: string;
}) {
  const left = whatsLeft(cat, guide, apps);
  const going = guide.progress.some((p) => p.state === "waiting" || p.state === "installing");
  const many = (guide.apps ?? []).length > 1;
  return (
    <Screen onSubmit={onFinish}>
      <Head title={`${name || "Fog"} is ready`}>
        {!guide.apps?.length ? "Add apps whenever you like, from the App store."
          : going ? "Your apps finish on their own. You can start on these now."
          : many ? "Your apps connect to each other as you sign in to each one."
          : "What's left is yours to fill in."}
      </Head>
      {(left.length > 0 || passkeyPage || noDomain) && (
        <ScrollBox label="What's left for you">
          {noDomain && (
            <LeftRow href={paths.settings("network/domain")} icon={<Globe className="size-[18px]" />} title="Domain" what="Add one for passkeys and the apps that need it" />
          )}
          {passkeyPage && (
            <LeftRow href={passkeyPage} icon={<KeyRound className="size-[18px]" />} title="Passkey" what="Create one to skip your password" />
          )}
          {left.map(({ id, what, href, urgent }) => {
            const entry = cat.entries.find((e) => e.id === id);
            return (
              <LeftRow key={id} href={href} icon={<AppIcon entry={entry} size={28} />} title={entry?.title ?? id} what={what} urgent={urgent} />
            );
          })}
        </ScrollBox>
      )}
      <ErrorLine error={error} />
      <Actions label="Open Fog" busy={busy && "Opening…"} />
    </Screen>
  );
}
