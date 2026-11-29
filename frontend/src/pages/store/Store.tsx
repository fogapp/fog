// The store's front page, and the switch to one app's listing. Browsing is
// a search box, the categories as pills — Certified among them, for the
// apps built for Fog — a featured row, and every category as a section of
// cards: each card the icon, the name, one line, and what pressing it
// will get you: an install, an app that is already here, or the reason it
// can't run.
//
// Only enabled entries appear; which ones is decided in the store's own
// settings (StoreSettings.tsx), behind the cog at the end of the search
// row: ?settings=1. ?app=<id> opens a listing, so a card, a companion, or
// a link from anywhere else lands on the same page.

import { useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { BadgeCheck, Settings } from "lucide-react";
import type { Capacity, CatalogEntry, CatalogResponse } from "../../api";
import AppIcon from "../../components/AppIcon";
import CertifiedBadge from "../../components/CertifiedBadge";
import { LoadError, Loading } from "../../components/Async";
import { SectionHead } from "../../components/Section";
import { FilterPills } from "../../components/Tabs";
import { useApps } from "../../lib/useApps";
import { TONE_TEXT, cardLine, useCapacity } from "../../lib/useCapacity";
import { paths } from "../../lib/paths";
import Listing from "./Listing";
import StoreSettings from "./StoreSettings";
import { catalogQuery } from "../../queries";
import { control } from "../../components/Field";
import { buttonClass } from "../../components/Button";
import { Hint } from "@/fog-ui/fog/hint";

// Two pills that aren't categories of the catalog's: everything, and the
// apps built for Fog. Spelled so no catalog's category can collide.
const ALL = "\u0000all";
const CERTIFIED = "\u0000certified";

// How many apps the featured row adds beyond the certified ones.
const FEATURED_PICKS = 3;

export default function Store() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const appId = params.get("app");
  const settings = params.has("settings");
  const catalog = useQuery({
    ...catalogQuery,
  });
  const apps = useApps();
  const installed = useMemo(() => new Set((apps.data ?? []).map((a) => a.name)), [apps.data]);

  // The settings draw their own loading and failure: the way out of a
  // catalog that won't load is on that page.
  if (settings && !appId) return <StoreSettings />;

  if (!catalog.data) {
    return catalog.isError
      ? <LoadError label="Couldn't load the app catalog." error={catalog.error} onRetry={() => catalog.refetch()} />
      : <Loading label="Loading the app catalog…" />;
  }

  if (appId) {
    const entry = catalog.data.entries.find((e) => e.id === appId);
    if (!entry) {
      return (
        <div className="space-y-3">
          <p className="text-sm text-ink-muted">There's no app called “{appId}” in the catalog.</p>
          <Link to={paths.newApp} className="text-sm text-accent hover:underline">← App store</Link>
        </div>
      );
    }
    return (
      <Listing
        entry={entry}
        all={catalog.data.entries}
        installed={installed}
        onBack={() => navigate(paths.newApp)}
      />
    );
  }

  return <Browse catalog={catalog.data} installed={installed} />;
}

function Browse({ catalog, installed }: { catalog: CatalogResponse; installed: Set<string> }) {
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState(ALL);
  const capacity = useCapacity();
  const fits = capacity.data?.fits ?? {};

  const enabled = useMemo(() => {
    const on = new Set(catalog.enabled);
    return catalog.entries.filter((e) => on.has(e.id));
  }, [catalog]);
  const hidden = catalog.entries.length - enabled.length;

  // Categories in catalog order — the order the sections appear in.
  const categories = useMemo(() => [...new Set(enabled.map((e) => e.category))], [enabled]);

  const anyCertified = enabled.some((e) => e.certified);
  const pills = [
    { id: ALL, label: "All" },
    ...(anyCertified ? [{ id: CERTIFIED, label: "Certified", icon: BadgeCheck }] : []),
    ...categories.map((c) => ({ id: c, label: c })),
  ];
  // A pill that has gone — its last app switched off — falls back to All.
  const active = pills.some((p) => p.id === category) ? category : ALL;

  const q = search.trim().toLowerCase();
  const shown = enabled.filter(
    (e) =>
      (active === ALL || (active === CERTIFIED ? !!e.certified : e.category === active)) &&
      (!q ||
        e.title.toLowerCase().includes(q) ||
        e.description.toLowerCase().includes(q) ||
        (e.highlights ?? []).some((h) => h.toLowerCase().includes(q))),
  );
  const grouped = new Map<string, CatalogEntry[]>();
  for (const e of shown) grouped.set(e.category, [...(grouped.get(e.category) ?? []), e]);

  // The featured row: every app built for Fog, then the first few others
  // with pictures — when nothing has narrowed the page. A search or a
  // category is the operator's own shortlist, and a row of unrelated apps
  // above it is in the way. An app already here isn't featured: the row
  // is for what the household might add next.
  const fresh = enabled.filter((e) => !installed.has(e.id));
  const featured = !q && active === ALL
    ? [
        ...fresh.filter((e) => e.certified),
        ...fresh.filter((e) => !e.certified && e.screenshots?.length).slice(0, FEATURED_PICKS),
      ]
    : [];

  return (
    <div className="space-y-10">
      <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search apps…"
          aria-label="Search the app store"
          className={`${control} w-full max-w-xs`}
        />
        {pills.length > 2 && (
          <FilterPills label="Category" active={active} onChange={setCategory} items={pills} />
        )}
        <Hint text="App store settings">
          <Link
            to={paths.storeSettings}
            aria-label="App store settings"
            className={`${buttonClass("ghost")} ml-auto !px-2`}
          >
            <Settings aria-hidden />
          </Link>
        </Hint>
      </div>

      {enabled.length === 0 && (
        <p className="text-sm text-ink-muted">
          No apps are enabled yet. Choose which ones appear in the{" "}
          <Link to={paths.storeSettings} className="text-accent hover:underline">app store's settings</Link>.
        </p>
      )}
      {enabled.length > 0 && shown.length === 0 && (
        <p className="text-sm text-ink-muted">
          No apps match “{search.trim()}”{active !== ALL ? ` under ${active === CERTIFIED ? "Certified" : active}` : ""}.
          {hidden > 0 && <> {hidden} more {hidden === 1 ? "is" : "are"} hidden — see the <Link to={paths.storeSettings} className="underline">app store's settings</Link>.</>}
        </p>
      )}

      {featured.length > 0 && (
        <section>
          <SectionHead title="Featured" />
          <div className="mt-4 grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
            {featured.map((e) => (
              <Link
                key={e.id}
                to={paths.storeApp(e.id)}
                className="group overflow-hidden rounded-lg border border-veil-edge bg-veil transition-colors hover:border-edge-hover"
              >
                {/* No picture yet: the app's own icon stands in, so the row
                    keeps one shape. */}
                <div className="flex aspect-[16/9] items-center justify-center overflow-hidden border-b border-hair bg-code">
                  {e.screenshots?.length ? (
                    <img
                      src={e.screenshots[0].src}
                      alt={e.screenshots[0].alt}
                      loading="lazy"
                      className="h-full w-full object-cover object-top"
                    />
                  ) : (
                    <AppIcon entry={e} size={88} />
                  )}
                </div>
                <div className="flex items-center gap-3 p-3.5">
                  <AppIcon entry={e} size={44} />
                  <span className="min-w-0 flex-1">
                    <Title entry={e} />
                    <span className="block truncate text-hint text-ink-muted">{e.description}</span>
                  </span>
                  <Chip entry={e} installed={false} />
                </div>
              </Link>
            ))}
          </div>
        </section>
      )}

      {[...grouped.entries()].map(([cat, list]) => (
        <section key={cat}>
          <SectionHead title={cat} right={<span className="text-hint text-ink-muted">{list.length} {list.length === 1 ? "app" : "apps"}</span>} />
          <div className="mt-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {list.map((e) => (
              <Link
                key={e.id}
                to={paths.storeApp(e.id)}
                className="flex items-center gap-3.5 rounded-lg border border-veil-edge bg-veil p-3.5 transition-colors hover:border-edge-hover"
              >
                <AppIcon entry={e} size={56} />
                <span className="min-w-0 flex-1">
                  <Title entry={e} />
                  <span className="mt-0.5 line-clamp-2 text-hint leading-snug text-ink-muted">{e.description}</span>
                  {/* Already here: what it would add is moot, so no verdict. */}
                  <Cost entry={e} fit={installed.has(e.id) ? undefined : fits[e.id]} />
                </span>
                <Chip entry={e} installed={installed.has(e.id)} />
              </Link>
            ))}
          </div>
        </section>
      ))}

      {hidden > 0 && shown.length > 0 && (
        <p className="text-hint text-ink-muted">
          {hidden} more {hidden === 1 ? "app is" : "apps are"} not shown. Choose which appear in the{" "}
          <Link to={paths.storeSettings} className="underline hover:text-ink">app store's settings</Link>.
        </p>
      )}
    </div>
  );
}

// A card's name, with the checkmark beside it when the app is built for
// Fog. The name truncates; the mark never does.
function Title({ entry }: { entry: CatalogEntry }) {
  return (
    <span className="flex items-center gap-1.5">
      <span className="truncate text-sm font-medium text-ink">{entry.title}</span>
      {entry.certified && <CertifiedBadge />}
    </span>
  );
}

// One line of cost under a card's description, amber when it would not
// fit plainly.
function Cost({ entry, fit }: { entry: CatalogEntry; fit: Capacity["fits"][string] | undefined }) {
  const line = cardLine(entry, fit);
  if (!line) return null;
  return <span className={`mt-1 block truncate text-[11px] ${line.tone === "ok" ? "text-ink-muted" : TONE_TEXT[line.tone]}`}>{line.text}</span>;
}

// What pressing the card gets you. The chip is part of the card, not a
// second button: the card is one link, and this is its answer.
function Chip({ entry, installed }: { entry: CatalogEntry; installed: boolean }) {
  if (installed) {
    return (
      <span className="shrink-0 rounded-full border border-veil-edge bg-hover px-2.5 py-0.5 text-xs font-medium text-ink-muted">
        Installed
      </span>
    );
  }
  if (entry.blocker) {
    return (
      <span className="shrink-0 rounded-full border border-warn/30 bg-warn/10 px-2.5 py-0.5 text-xs font-medium text-warn" title={entry.blocker}>
        Can't run here
      </span>
    );
  }
  return (
    <span className={buttonClass("secondary", "sm")}>
      Install
    </span>
  );
}
