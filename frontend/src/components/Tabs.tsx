// fog's tab strips, in two looks — pills for a strip inside a page, an
// underline row for the strip that sits under a page header — and two kinds:
//
// - Tabs that swap a panel in place (?tab=, or state): Tabs around the strip
//   (TabList) and the panel (TabPanel). fog-ui's tabs (Radix) give them their
//   semantics: one stop in the Tab order, the arrows switch as they go, the
//   panel is named by its tab. The value lives where the page keeps it —
//   ?tab= through useTabParam, so a refresh or a shared link lands on the
//   right view.
// - Tabs that are pages (the app page's sections, Drive, Settings): links in
//   a nav (TabNav), the current one aria-current, looking the same.
//
// Filters are not tabs: they stay chips (FilterPills, the error tables).

import type { ComponentType, ReactNode } from "react";
import { cn } from "cn";
import { Link, NavLink, useSearchParams } from "react-router-dom";
import { Tabs as TabsRoot, TabsContent, TabsList, TabsTrigger } from "@/fog-ui/ui/tabs";
import Badge from "./Badge";
import { Spinner } from "./Async";

export interface TabItem<T extends string = string> {
  id: T;
  label: string;
  // A 16px line icon before the label (lucide-react).
  icon?: ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  count?: number;
  hot?: boolean;
  // Work is running behind this tab (the app page's Updates, mid-deploy).
  busy?: boolean;
  // Page tabs (TabNav) only: the link target, and whether to match the URL
  // exactly (the index tab).
  to?: string;
  end?: boolean;
}

export type TabLook = "pills" | "underline" | "chips";

// The active tab is lit the way the active sidebar row is: the beacon, as a
// tint behind a pill or the line under an underline tab. Chips are the
// lighter rounded pills a section inside a tab uses (an app's docs).
const LOOK: Record<TabLook, { base: string; on: string; off: string }> = {
  pills: {
    base: "flex h-7 items-center gap-1.5 rounded-md px-2.5 text-cell font-medium transition-colors",
    on: "bg-accent/10 text-accent",
    off: "text-ink-muted hover:bg-hover hover:text-ink",
  },
  underline: {
    base: "flex items-center gap-1.5 border-b-2 pb-2.5 pt-1 text-sm font-medium transition-colors",
    on: "border-accent text-ink",
    off: "border-transparent text-ink-muted hover:text-ink",
  },
  chips: {
    base: "flex items-center whitespace-nowrap rounded-full border px-2.5 py-[3px] text-xs transition-colors",
    on: "border-accent/30 bg-accent/10 text-accent",
    off: "border-veil-edge text-ink-muted hover:text-ink",
  },
};

// The same looks on fog-ui's trigger, whose own classes (a raised pill, a
// line drawn by ::after, dark: borders and tints) are cleared or outranked.
// Its cn() takes fog's text-cell for a colour and would drop it, so the
// pill's size is spelled as a length here.
const TRIGGER: Record<TabLook, string> = {
  pills:
    "flex h-7 flex-none items-center justify-start gap-1.5 rounded-md border-0 px-2.5 py-0 text-[length:var(--text-cell)] leading-(--text-cell--line-height) font-medium text-ink-muted shadow-none! transition-colors hover:bg-hover hover:text-ink " +
    "data-[state=active]:bg-accent/10! data-[state=active]:text-accent!",
  underline:
    "flex h-auto flex-none items-center justify-start gap-1.5 rounded-none border-0 border-b-2 border-transparent px-0 pb-2.5 pt-1 text-sm font-medium text-ink-muted shadow-none! transition-colors hover:text-ink " +
    "focus-visible:border-transparent data-[state=active]:border-accent! data-[state=active]:bg-transparent! data-[state=active]:text-ink!",
  chips:
    "flex h-auto flex-none items-center whitespace-nowrap rounded-full border border-veil-edge px-2.5 py-[3px] text-xs font-normal text-ink-muted shadow-none! transition-colors hover:text-ink " +
    "data-[state=active]:border-accent/30! data-[state=active]:bg-accent/10! data-[state=active]:text-accent!",
};
// fog's own focus ring — one accent line — drawn inside the tab, so a strip
// that clips its overflow still shows it.
const FOCUS = "after:hidden focus-visible:ring-0 focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-accent";

const STRIP: Record<TabLook, (inline: boolean) => string> = {
  pills: (inline) => `flex flex-wrap gap-1 ${inline ? "" : "border-b border-hair pb-3"}`,
  underline: (inline) => `flex flex-wrap gap-x-5 ${inline ? "" : "border-b border-hair"}`,
  chips: () => "flex flex-wrap gap-1.5",
};

function Body<T extends string>({ t }: { t: TabItem<T> }) {
  return (
    <>
      {t.icon && <t.icon className="size-4 shrink-0 opacity-80" aria-hidden />}
      {t.label}
      {t.busy && <Spinner />}
      {t.count !== undefined && <Badge count={t.count} hot={t.hot} />}
    </>
  );
}

// The root of a strip and its panel. It renders a block the page styles as
// the container that holds both (a flex column, a spaced stack).
export function Tabs<T extends string>({ value, onChange, className, children }: {
  value: T;
  onChange: (id: T) => void;
  className?: string;
  children: ReactNode;
}) {
  return (
    <TabsRoot value={value} onValueChange={(v) => onChange(v as T)} className={cn("block gap-0", className)}>
      {children}
    </TabsRoot>
  );
}

// The strip, inside Tabs.
export function TabList<T extends string>({ items, label, variant = "pills", inline = false }: {
  items: readonly TabItem<T>[];
  label: string;
  variant?: TabLook;
  // Inline: the strip sits in a row that draws its own hairline (the
  // subheader), so it brings no border of its own.
  inline?: boolean;
}) {
  return (
    <TabsList aria-label={label} className={cn("h-auto w-auto justify-start rounded-none bg-transparent p-0 group-data-[orientation=horizontal]/tabs:h-auto", STRIP[variant](inline))}>
      {items.map((t) => (
        <TabsTrigger key={t.id} value={t.id} className={`${TRIGGER[variant]} ${FOCUS}`}>
          <Body t={t} />
        </TabsTrigger>
      ))}
    </TabsList>
  );
}

// The active tab's panel, named by its tab. One panel, for the active value.
export function TabPanel({ value, className, children }: { value: string; className?: string; children: ReactNode }) {
  return (
    <TabsContent value={value} className={cn("flex-none", className)}>
      {children}
    </TabsContent>
  );
}

// Page tabs: links in a nav. Links whose "you are here" is wider than the
// link itself — Drive's Files tab stays lit inside every folder it points
// past — come with `active` and settle it themselves; the rest let the URL
// match.
export function TabNav<T extends string>({ items, active, label, variant = "pills", inline = false }: {
  items: readonly (TabItem<T> & { to: string })[];
  active?: T;
  label: string;
  variant?: Exclude<TabLook, "chips">;
  inline?: boolean;
}) {
  const look = LOOK[variant];
  // Plain strings, not cn(): it would read text-cell as a colour.
  const cls = (on: boolean) => `${look.base} ${on ? look.on : look.off}`;
  return (
    <nav aria-label={label} className={STRIP[variant](inline)}>
      {items.map((t) =>
        active !== undefined ? (
          <Link key={t.id} to={t.to} aria-current={t.id === active ? "page" : undefined} className={cls(t.id === active)}>
            <Body t={t} />
          </Link>
        ) : (
          <NavLink key={t.id} to={t.to} end={t.end} className={({ isActive }) => cls(isActive)}>
            <Body t={t} />
          </NavLink>
        ),
      )}
    </nav>
  );
}

// A filter drawn as pills (the store's categories): it narrows the list
// below, it doesn't swap a panel, so it's a group of toggles, not tabs.
export function FilterPills<T extends string>({ items, active, onChange, label }: {
  items: readonly TabItem<T>[];
  active: T;
  onChange: (id: T) => void;
  label: string;
}) {
  const look = LOOK.pills;
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-1">
      {items.map((t) => (
        <button
          key={t.id}
          type="button"
          onClick={() => onChange(t.id)}
          aria-pressed={t.id === active}
          className={`${look.base} ${t.id === active ? look.on : look.off}`}
        >
          <Body t={t} />
        </button>
      ))}
    </div>
  );
}

// The ?tab= half of a query-routed strip. The first id is the default and is
// written as the absence of the param, so the canonical URL for the default
// view stays clean. Switching tabs drops the other params by default — a
// selection made on one tab (?g=, ?show=) has no meaning on the next — unless
// the caller asks to keep them.
export function useTabParam<T extends string>(
  ids: readonly T[],
  opts?: { key?: string; keepParams?: boolean },
): [T, (id: T) => void] {
  const key = opts?.key ?? "tab";
  const [params, setParams] = useSearchParams();
  const raw = params.get(key);
  const active = (ids as readonly string[]).includes(raw ?? "") ? (raw as T) : ids[0];
  const set = (id: T) => {
    const next = opts?.keepParams ? new URLSearchParams(params) : new URLSearchParams();
    if (id === ids[0]) next.delete(key);
    else next.set(key, id);
    setParams(next, { replace: true });
  };
  return [active, set];
}
