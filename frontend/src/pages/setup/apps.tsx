// The two screens that install things: what fog will be used for, and the
// AI and developer tools that go with it.

import type { CatalogEntry, CatalogPack, CatalogResponse } from "../../api";
import { ErrorLine } from "../../components/Async";
import AppIcon from "../../components/AppIcon";
import { approx } from "../../lib/useCapacity";
import { appsOf, entriesOf, isAi, memoryOf, type AiChoice, type Provider } from "./choices";
import { Actions, Box, Choice, Head, PickRow, ScrollBox, TextField, sentence, textLink } from "./parts";
import { Screen } from "./first";

function icons(cat: CatalogResponse, pack: CatalogPack) {
  // What the use is about first; what only helps it after.
  const entries = entriesOf(cat, pack.apps);
  const helps = (e: CatalogEntry) => entries.some((o) => o.spec.dependencies?.includes(e.id));
  return [...entries].sort((a, b) => Number(helps(a)) - Number(helps(b)))
    .map((e) => <span key={e.id} title={e.title}><AppIcon entry={e} size={25} /></span>);
}

function PackRow({ cat, pack, chosen, installed, onToggle }: {
  cat: CatalogResponse;
  pack: CatalogPack;
  chosen: string[];
  installed: string[];
  onToggle: (id: string) => void;
}) {
  const on = chosen.includes(pack.id);
  // Once its apps are going in, taking a use back is uninstalling them,
  // which is done from each one's page.
  const done = on && pack.apps.every((a) => installed.includes(a));
  // Said shortly: the screen before this one was about the domain.
  const why = pack.blocker && entriesOf(cat, pack.apps).some((e) => e.needsDomain && e.blocker === pack.blocker) ? "Needs a domain" : pack.blocker;
  return (
    <PickRow on={on} onToggle={() => onToggle(pack.id)} disabled={!!pack.blocker || done}
      title={pack.title} blurb={why || pack.blurb.replace(/\.$/, "")} icons={icons(cat, pack)} />
  );
}

const counted = (n: number) => (n === 1 ? "1 app" : `${n} apps`);

function cost(cat: CatalogResponse, ids: string[], memTotal: number | undefined): string {
  const need = memoryOf(entriesOf(cat, ids));
  if (!need) return "";
  return `About ${approx(need)}${memTotal ? ` of ${approx(memTotal)}` : ""} memory`;
}

interface AppsProps {
  cat: CatalogResponse;
  chosen: string[];
  installed: string[];
  onToggle: (id: string) => void;
  memTotal?: number;
  busy: boolean;
  error: string;
  onNext: () => void;
}

export function Uses({ cat, chosen, installed, onToggle, memTotal, busy, error, onNext }: AppsProps) {
  const ids = appsOf(cat.packs, chosen);
  const more = ids.filter((id) => !installed.includes(id)).length;
  return (
    <Screen onSubmit={onNext}>
      <Head title="How will you use Fog?" />
      <ScrollBox label="How will you use Fog?">
        {cat.packs.filter((p) => !p.extra).map((p) => (
          <PackRow key={p.id} cat={cat} pack={p} chosen={chosen} installed={installed} onToggle={onToggle} />
        ))}
      </ScrollBox>
      <ErrorLine error={error} />
      <Actions label={more ? `Install ${counted(more)}` : "Continue"} busy={busy && "Starting…"} note={cost(cat, ids, memTotal)} />
    </Screen>
  );
}

const PROVIDERS: { id: Provider; label: string }[] = [
  { id: "anthropic", label: "Anthropic" },
  { id: "openrouter", label: "OpenRouter" },
  { id: "local", label: "Local" },
];

const KEYS = {
  anthropic: { label: "Anthropic API key", placeholder: "sk-ant-…", what: "Claude models, billed to your Anthropic account.", url: "https://console.anthropic.com/settings/keys" },
  openrouter: { label: "OpenRouter API key", placeholder: "sk-or-…", what: "Models from OpenAI, Google and others, billed to your OpenRouter account.", url: "https://openrouter.ai/settings/keys" },
};

export function Extras({ cat, chosen, installed, onToggle, memTotal, busy, error, onNext, ai, onAi, domain }: AppsProps & {
  ai: AiChoice;
  onAi: (a: AiChoice) => void;
  domain: string;
}) {
  const extras = cat.packs.filter((p) => p.extra);
  const ids = appsOf(cat.packs, chosen);
  const more = ids.filter((id) => !installed.includes(id)).length;
  return (
    <Screen onSubmit={onNext}>
      <Head title={extras.every(isAi) ? "Add AI" : extras.some(isAi) ? "Add AI and developer tools" : "Add developer tools"}>
        {extras.length > 1 ? "Both are optional, and you can add them later." : "It's optional, and you can add it later."}
      </Head>
      {extras.map((p) => (
        <Box key={p.id}>
          <PackRow cat={cat} pack={p} chosen={chosen} installed={installed} onToggle={onToggle} />
          {isAi(p) && chosen.includes(p.id) && !p.apps.every((a) => installed.includes(a)) && (
            <Ai cat={cat} pack={p} ids={ids} ai={ai} onAi={onAi} domain={domain} />
          )}
        </Box>
      ))}
      <ErrorLine error={error} />
      <Actions label={more ? `Install ${more} more` : "Continue"} busy={busy && "Starting…"} note={more ? cost(cat, ids, memTotal) : ""} />
    </Screen>
  );
}

function Ai({ cat, pack, ids, ai, onAi, domain }: {
  cat: CatalogResponse;
  pack: CatalogPack;
  ids: string[];
  ai: AiChoice;
  onAi: (a: AiChoice) => void;
  domain: string;
}) {
  const k = ai.provider && ai.provider !== "local" ? KEYS[ai.provider] : undefined;
  const able = entriesOf(cat, pack.keyApps ?? []);
  const supported = able.filter((e) => ids.includes(e.id));
  return (
    <div className="flex flex-col gap-3.5 border-t border-hair p-3.5 [@media(max-height:780px)]:gap-2.5 [@media(max-height:780px)]:py-3">
      <Choice label="Where the AI comes from" options={PROVIDERS} value={ai.provider} onChange={(provider) => onAi({ provider, key: "" })} />
      {!ai.provider && <p className="text-hint text-ink-muted">Choose who runs the models. You can add another later, in Think.</p>}
      {k && (
        <>
          <TextField key={ai.provider} label={k.label} type="password" autoComplete="off" placeholder={k.placeholder} value={ai.key} onChange={(e) => onAi({ ...ai, key: e.target.value })}
            hint={<>{k.what}{" "}<a href={k.url} target="_blank" rel="noreferrer" className={textLink}>Get a key</a></>} />
          <div className={supported.length > 0 ? "flex items-center gap-3" : "space-y-1"}>
            <p className="text-sm font-medium text-ink">Supported apps</p>
            {supported.length > 0 ? (
              <div className="flex gap-1.5">
                {supported.map((e) => <span key={e.id} title={e.title}><AppIcon entry={e} size={26} /><span className="sr-only">{e.title}</span></span>)}
              </div>
            ) : (
              <p className="text-hint text-ink-muted">None of your apps use it yet. {sentence(able.map((e) => e.title))} can.</p>
            )}
          </div>
        </>
      )}
      {ai.provider === "local" && <Local domain={domain} />}
    </div>
  );
}

// How a machine of their own comes to run the models, once Think is there
// for it to join.
function Local({ domain }: { domain: string }) {
  const steps = [
    "Install Think on the machine",
    domain
      ? <>Run this there, and approve it in Fog<code className="mt-1.5 block break-all rounded-[7px] bg-fog-800 px-2.5 py-1.5 font-mono text-xs">think join https://think-api.{domain}</code></>
      : "Run the join command Think shows you",
    "Pick a model in Think and press Run",
  ];
  return (
    <div className="space-y-2.5 text-hint text-ink">
      <p className="text-ink-muted">Models stay on your own Mac, Linux or Windows machine. Once Think is installed:</p>
      <ol className="space-y-2">
        {steps.map((s, i) => (
          <li key={i} className="flex gap-2.5">
            <span aria-hidden className="grid size-5 shrink-0 place-items-center rounded-full bg-fog-800 text-xs font-semibold">{i + 1}</span>
            <span className="min-w-0">{s}</span>
          </li>
        ))}
      </ol>
    </div>
  );
}
