// What the chosen uses come to: which apps, what they need of the machine,
// and the request that installs them.

import type { CatalogEntry, CatalogPack, CatalogResponse, SetupGuide } from "../../api";
import { buildInstallPayload, defaultValues } from "../store/install";
import type { PreviewApp } from "./Preview";

// The provider whose key AI is given, and the option of its app that takes
// the key. "local" is none: the household's own machines.
export type Provider = NonNullable<SetupGuide["ai"]>;
const KEY_OPTION: Record<Exclude<Provider, "local">, string> = {
  anthropic: "ANTHROPIC_API_KEY",
  openrouter: "OPENROUTER_API_KEY",
};
const ALLOW_OPTION = "THINK_SERVER_FRONTIER_APPS";

export interface AiChoice {
  provider?: Provider;
  key: string;
}

// The AI pack is the one with apps a provider's key is of use to.
export const isAi = (p: CatalogPack) => p.extra === true && (p.keyApps ?? []).length > 0;

// Every app the packs name, each once, in the order they install. The
// server works the same list out for itself (catalog.PackApps).
export function appsOf(packs: CatalogPack[], chosen: string[]): string[] {
  return [...new Set(packs.filter((p) => chosen.includes(p.id)).flatMap((p) => p.apps))];
}

export function entriesOf(cat: CatalogResponse | undefined, ids: string[]): CatalogEntry[] {
  return ids.flatMap((id) => cat?.entries.find((e) => e.id === id) ?? []);
}

export const memoryOf = (entries: CatalogEntry[]) => entries.reduce((sum, e) => sum + (e.footprint?.memory ?? 0), 0);

// An app that only helps another rides on that one's row, as it does on
// Home once both are installed.
export function previewApps(entries: CatalogEntry[], progress: SetupGuide["progress"]): PreviewApp[] {
  const helperOf = (e: CatalogEntry) => entries.filter((h) => e.spec.dependencies?.includes(h.id));
  const helpers = new Set(entries.flatMap(helperOf).map((h) => h.id));
  return entries
    .filter((e) => !helpers.has(e.id))
    .map((entry) => ({ entry, helpers: helperOf(entry).map((h) => h.title), state: progress.find((p) => p.name === entry.id)?.state }));
}

// The install request: every chosen app that isn't installed yet, from its
// own defaults, with the AI key put where its app reads it.
export function installRequest(cat: CatalogResponse, chosen: string[], installed: string[], ai?: AiChoice) {
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "Etc/UTC";
  const all = appsOf(cat.packs, chosen);
  const aiPack = cat.packs.find((p) => isAi(p) && chosen.includes(p.id));
  const provider = aiPack ? ai?.provider : undefined;
  const key = provider && provider !== "local" ? (ai?.key.trim() ?? "") : "";
  const apps: Record<string, ReturnType<typeof buildInstallPayload>> = {};
  for (const entry of entriesOf(cat, all.filter((id) => !installed.includes(id)))) {
    const values = defaultValues(entry, tz);
    if (key && provider && provider !== "local" && aiPack?.apps.includes(entry.id)) {
      const takes = (name: string) => entry.options?.some((o) => o.key === name);
      if (takes(KEY_OPTION[provider])) values[KEY_OPTION[provider]] = key;
      // Shown beside the key as "Supported apps": those are allowed it.
      if (takes(ALLOW_OPTION)) values[ALLOW_OPTION] = (aiPack.keyApps ?? []).filter((a) => all.includes(a)).join(",");
    }
    apps[entry.id] = buildInstallPayload(entry, values, {}, entry.id);
  }
  return { packs: chosen, apps, ai: provider ?? "", aiKey: key !== "" };
}
