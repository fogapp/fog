// The sidebar is the map of fog, and it is the same map on every page:
// Home, Inbox, and Drive, the apps and their folders, every peer under the
// Connect heading, and Maintenance — in that order until the person
// arranges it otherwise (Settings › Preferences › Sidebar,
// lib/arrangement.ts): anything below Home can be moved or taken out, and
// Home stays where it is. Where you are inside an app is the app page's business —
// its tabs — so entering an app never redraws this column into something
// else. Settings is the cog in the dock at the foot, beside the inbox's bell
// and your account menu (fog-ui SIDEBAR.md, fog's standard for every app's
// sidebar). It folds to icons (⌘B); on a phone it is a sheet, opened from
// the bar across the top of the page.
//
// Settings is the one place the column does change. Its pages are many and
// grouped, and a cog menu away from each other is too far, so on any
// Settings page the sidebar becomes Settings' own map: Home to leave by,
// the overview, and the six areas, the one you are in open to its pages
// (SettingsNav). Leave Settings and the map of fog is back as it was.
//
// Basic mode keeps the one thing a household navigates by: the app list.

import { useEffect, useMemo, useRef, useState } from "react";
import { BookOpen, ChevronDown, CircleArrowUp, ChevronRight, Folder, FolderClosed, FolderOpen, Globe, HardDrive, House, Inbox, LayoutGrid, Network, Search, Server, Settings2, SlidersHorizontal, Users, Wrench, type LucideIcon } from "lucide-react";
import { Link, NavLink, useLocation, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import type { AppStatus, ShellApp } from "../api";
import { useApps } from "../lib/useApps";
import { useInboxCounts } from "../lib/useInbox";
import { filesRelFromPath, paths } from "../lib/paths";
import { useSidebarTheme } from "../theme";
import { useFilePins, usePinActions } from "../lib/useFilePins";
import { useSidebarFold } from "../lib/useSidebarFold";
import { useStarredApps } from "../lib/useStarredApps";
import { APPS, entryHidden, filedUnder, folderOfKey, isPageKey, layoutApps, topEntries, useArrangement, useArrangementReady, useSaveArrangement } from "../lib/arrangement";
import { SidebarDragProvider, appRowId, useEntryDrag, useSidebarDrag } from "../lib/sidebarDrag";
import { liveDeploysQuery, setClosedDeploys, useClosedDeploys } from "../lib/deployTray";
import { shellIcon, useShell } from "../lib/shell";
import { peerLabel } from "../lib/format";
import { SETTINGS_AREAS, settingsPageTo, type SettingsAreaId } from "../lib/settings";
import { SettingsBadge } from "./SettingsBadges";
import { Dot } from "../pages/app/cockpit";
import { peerTone, stateWord } from "../pages/federation/data";
import { SidebarBrand } from "../fog-ui/fog/sidebar";
import {
  Sidebar as FogSidebar,
  SidebarContent,
  SidebarGroup,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarRail,
  useSidebar,
} from "../fog-ui/ui/sidebar";
import { Spinner } from "./Async";
import Badge from "./Badge";
import Dock from "./Dock";
import Logo from "./Logo";
import { StateDot } from "./StateBadge";
import { driftQuery, federationQuery, maintenanceSettingsQuery } from "../queries";
import { Hint } from "@/fog-ui/fog/hint";

// A row: muted until hovered. The active row is the beacon: its tint
// behind, its colour on the words.
const ROW = "text-ink-muted hover:text-ink data-[active=true]:bg-accent/10 data-[active=true]:font-medium data-[active=true]:text-accent";

// A heading an app is about to be dropped into.
const INTO = "bg-accent/10 text-ink ring-1 ring-inset ring-accent";

// What rides at a row's end — a count, a dot — goes when the sidebar is
// folded to icons, where the row is only its icon.
const END = "ml-auto flex items-center gap-2 group-data-[collapsible=icon]:hidden";

// Following a link closes the phone's sheet; on a wider screen it is a no-op.
function useCloseSheet() {
  const { setOpenMobile } = useSidebar();
  return () => setOpenMobile(false);
}

// A row with rows under it folds them away. Its icon turns into the fold's
// chevron while the row is hovered (or the chevron has the keyboard), and the
// chevron is a button of its own laid over the icon: a click there folds, a
// click anywhere else on the row still goes to the page. Folded to icons the
// rows under it are gone anyway, so the chevron is too.
function NavIcon({ icon: Icon, folds }: { icon: LucideIcon; folds?: boolean }) {
  return (
    <Icon
      className={`opacity-80 ${folds ? "transition-opacity group-hover/fold:opacity-0 group-has-[button:focus-visible]/fold:opacity-0 group-data-[collapsible=icon]:opacity-80!" : ""}`}
      aria-hidden
    />
  );
}

type Fold = { folded: boolean; toggle: () => void; label: string };

function FoldButton({ fold }: { fold: Fold }) {
  const Chevron = fold.folded ? ChevronRight : ChevronDown;
  const verb = fold.folded ? "Show" : "Hide";
  return (
    <Hint text={`${verb} ${fold.label}`}>
      <button
        type="button"
        onClick={fold.toggle}
        aria-expanded={!fold.folded}
        aria-label={`${verb} ${fold.label}`}
        className="absolute left-0 top-0 flex h-8 w-8 items-center justify-center rounded-md text-ink-muted opacity-0 transition-opacity hover:text-ink focus-visible:opacity-100 group-hover/fold:opacity-100 group-has-[a[data-active=true]]/fold:text-accent group-data-[collapsible=icon]:hidden"
      >
        <Chevron className="size-4" aria-hidden />
      </button>
    </Hint>
  );
}

export default function Sidebar({ handle, basic }: { handle: string; basic?: boolean }) {
  const closeSheet = useCloseSheet();
  const own = useSidebarTheme();
  const { pathname } = useLocation();
  const inSettings = !basic && (pathname === paths.settings() || pathname.startsWith(`${paths.settings()}/`));
  return (
    <FogSidebar collapsible="icon">
      {/* The sidebar's surface, drawn here rather than left to fog-ui's own
          wrapper so that in contrast mode it can be dark beside a light
          page: the attributes re-point every token inside it, on the desk
          and in the phone's sheet alike. */}
      <div {...own} className="flex h-full w-full flex-col bg-sidebar text-sidebar-foreground">
        <SidebarBrand mark={<Logo className="h-5" />} name="fog" link={<Link to={paths.home} onClick={closeSheet} />} />

        <SidebarContent className="gap-0">
          {inSettings ? (
            <nav aria-label="Settings" className="contents">
              <SettingsNav />
            </nav>
          ) : (
            <nav aria-label="fog" className="contents">
              <Nav basic={basic} />
            </nav>
          )}
        </SidebarContent>

        {!basic && <HiddenDeploys />}
        <Dock handle={handle} basic={basic} />
      </div>
      <SidebarRail />
    </FogSidebar>
  );
}

// Everything between the brand and the dock, in the person's order. Fog's
// pages and the apps are kept visibly apart, as they always were: a run of
// pages is one group and a run of the Apps list and folders another, with
// the sidebar's own gap between, wherever the person put them. Home leads
// the first run of pages, or stands alone above the apps if they lead.
// Basic mode keeps only the apps and their folders.
function Nav({ basic }: { basic?: boolean }) {
  const apps = useApps({ refetchInterval: 15000 });
  const arrangement = useArrangement();
  const starred = useStarredApps();
  const shell = useShell().filter((a) => a.nav);
  const maintenance = useQuery(maintenanceSettingsQuery).data?.enabled ?? false;
  // While the Apps list's filter is open its matches are all in that
  // list, so the folders step aside rather than show an app twice.
  const [filtering, setFiltering] = useState(false);
  const ready = useArrangementReady();
  const save = useSaveArrangement();
  const { isMobile, state } = useSidebar();

  const layout = useMemo(() => layoutApps(apps.data ?? [], arrangement, starred), [apps.data, arrangement, starred]);
  const top = topEntries(apps.data ?? [], arrangement, { shell: shell.map((a) => a.app), maintenance });
  const keys = top
    .filter((k) => !entryHidden(k, arrangement))
    .filter((k) => !basic || !isPageKey(k))
    .filter((k) => !(filtering && folderOfKey(k) !== undefined));

  const runs: { pages: boolean; keys: string[] }[] = [];
  for (const k of keys) {
    const pages = isPageKey(k);
    const last = runs[runs.length - 1];
    if (last && last.pages === pages) last.keys.push(k);
    else runs.push({ pages, keys: [k] });
  }
  const homeLeads = !basic && runs[0]?.pages === true;

  const entry = (k: string) => {
    const folder = folderOfKey(k);
    if (folder !== undefined) {
      return <FolderSection key={k} folder={folder} apps={layout.sections.find((s) => s.folder === folder)?.apps ?? []} />;
    }
    if (k.startsWith("shell:")) {
      const a = shell.find((x) => x.app === k.slice(6));
      return a ? <ShellRow key={k} app={a} /> : null;
    }
    switch (k) {
      case APPS: return <AppList key={k} onFiltering={setFiltering} />;
      case "inbox": return <InboxRow key={k} />;
      case "drive": return <DriveGroup key={k} />;
      case "docs": return <DocsRow key={k} />;
      case "connect": return <PeerList key={k} />;
      case "maintenance": return <MaintenanceRow key={k} />;
      default: return null;
    }
  };

  const home = <SidebarMenuItem><PageRow to={paths.home} end label="Home" icon={House} /></SidebarMenuItem>;
  // Dragging rows rearranges the sidebar (lib/sidebarDrag.tsx): not folded
  // to icons, not in the phone's sheet, not while the filter shows its
  // matches, and only once there is an arrangement to edit.
  const canDrag = ready && !!apps.data && !isMobile && state !== "collapsed" && !filtering;
  return (
    <SidebarDragProvider
      enabled={canDrag}
      arrangement={arrangement}
      apps={apps.data ?? []}
      top={top}
      shown={keys}
      onMove={save.mutate}
    >
      {!basic && !homeLeads && (
        <SidebarGroup>
          <SidebarMenu>{home}</SidebarMenu>
        </SidebarGroup>
      )}
      {runs.map((run, i) => (
        <SidebarGroup key={run.keys[0]}>
          <SidebarMenu>
            {i === 0 && homeLeads && home}
            {run.keys.map(entry)}
          </SidebarMenu>
        </SidebarGroup>
      ))}
    </SidebarDragProvider>
  );
}

const AREA_ICONS: Record<SettingsAreaId, LucideIcon> = {
  server: Server,
  updates: CircleArrowUp,
  network: Globe,
  storage: HardDrive,
  access: Users,
  preferences: SlidersHorizontal,
};

// The sidebar on a Settings page: Home, the way back to the rest of fog;
// then the overview and every area. The area you are in is open to its
// pages, each with its badge; the others are one row each, wearing their
// pages' badges so the row says why it wants a look. Folded to icons the
// areas are their icons, and the frame's strip of pages stands in for the
// list (pages/settings/Frame.tsx).
function SettingsNav() {
  const { pathname } = useLocation();
  const closeSheet = useCloseSheet();
  return (
    <>
      <SidebarGroup>
        <SidebarMenu>
          <SidebarMenuItem>
            <PageRow to={paths.home} end label="Home" icon={House} />
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarGroup>
      <SidebarGroup>
        <SidebarMenu>
          <SidebarMenuItem>
            <PageRow to={paths.settings()} end label="Settings" icon={Settings2} />
          </SidebarMenuItem>
          {SETTINGS_AREAS.map((a) => {
            const to = paths.settings(a.id);
            const open = pathname === to || pathname.startsWith(`${to}/`);
            // An area that is one page is a row of its own, with nothing under it.
            const single = a.pages.length === 1;
            return (
              <SidebarMenuItem key={a.id}>
                <SidebarMenuButton asChild isActive={open} tooltip={a.label} className={ROW}>
                  <Link to={paths.settings(settingsPageTo(a, a.pages[0]))} aria-current={single && open ? "page" : undefined} onClick={closeSheet}>
                    <NavIcon icon={AREA_ICONS[a.id]} />
                    <span>{a.label}</span>
                    {(!open || single) && (
                      <span className={END}>
                        {a.pages.map((p) => (
                          <SettingsBadge key={p.id} to={`${a.id}/${p.id}`} />
                        ))}
                      </span>
                    )}
                  </Link>
                </SidebarMenuButton>
                {open && !single && (
                  <SidebarMenuSub aria-label={`${a.label} settings`}>
                    {a.pages.map((p) => {
                      const page = paths.settings(settingsPageTo(a, p));
                      const here = pathname === page || pathname.startsWith(`${page}/`);
                      return (
                        <SidebarMenuSubItem key={p.id}>
                          <SidebarMenuSubButton asChild isActive={here} className={ROW}>
                            <Link to={page} aria-current={here ? "page" : undefined} onClick={closeSheet}>
                              <span className="min-w-0 flex-1 truncate">{p.label}</span>
                              <SettingsBadge to={`${a.id}/${p.id}`} />
                            </Link>
                          </SidebarMenuSubButton>
                        </SidebarMenuSubItem>
                      );
                    })}
                  </SidebarMenuSub>
                )}
              </SidebarMenuItem>
            );
          })}
        </SidebarMenu>
      </SidebarGroup>
    </>
  );
}

// A page of fog's own: an icon and a name, lit while you are on it (or
// anywhere under it, unless `end`).
// Deploys still running after the deploy tray was closed on them: the one
// sign, once the tray is out of the way, that they are — and the way back to
// it. Gone when they finish or the tray is showing them again.
function HiddenDeploys() {
  const closed = useClosedDeploys();
  const { data } = useQuery(liveDeploysQuery);
  const hidden = (data?.deploys ?? []).filter((d) => closed.has(d.app));
  if (hidden.length === 0) return null;
  const label = `Deploying ${hidden.length === 1 ? hidden[0].app : `${hidden.length} apps`}`;
  return (
    <SidebarGroup className="border-t border-sidebar-border">
      <SidebarMenu>
        <SidebarMenuItem>
          <SidebarMenuButton tooltip={`${label}: show progress`} onClick={() => setClosedDeploys(new Set())} className="text-ink-muted hover:text-ink">
            <span className="flex size-4 shrink-0 items-center justify-center">
              <Spinner />
            </span>
            <span className="truncate">{label}</span>
          </SidebarMenuButton>
        </SidebarMenuItem>
      </SidebarMenu>
    </SidebarGroup>
  );
}

function PageRow({ to, end, label, icon, fold, children }: {
  to: string;
  end?: boolean;
  label: string;
  icon: LucideIcon;
  fold?: Fold;
  /** What rides at the row's end: a count. */
  children?: React.ReactNode;
}) {
  const closeSheet = useCloseSheet();
  const { pathname } = useLocation();
  const active = end ? pathname === to : pathname === to || pathname.startsWith(`${to}/`);
  return (
    <>
      <SidebarMenuButton asChild isActive={active} tooltip={label} className={ROW}>
        <NavLink to={to} end={end} onClick={closeSheet}>
          <NavIcon icon={icon} folds={!!fold} />
          <span>{label}</span>
          {children && <span className={END}>{children}</span>}
        </NavLink>
      </SidebarMenuButton>
      {fold && <FoldButton fold={fold} />}
    </>
  );
}

function InboxRow() {
  const counts = useInboxCounts();
  const drag = useEntryDrag("inbox");
  return (
    <SidebarMenuItem {...drag.handlers} className={drag.dim}>
      {drag.line}
      <PageRow to={paths.inbox()} label="Inbox" icon={Inbox}>
        <Badge count={counts.total} hot={counts.hot} label="waiting in the inbox" />
      </PageRow>
    </SidebarMenuItem>
  );
}

function DocsRow() {
  const drag = useEntryDrag("docs");
  return (
    <SidebarMenuItem {...drag.handlers} className={drag.dim}>
      {drag.line}
      <PageRow to={paths.docs} label="Docs" icon={BookOpen} />
    </SidebarMenuItem>
  );
}

function DriveGroup() {
  const pins = useFilePins();
  const [folded, toggle] = useSidebarFold("drive");
  const fold = (pins.data?.length ?? 0) > 0 ? { folded, toggle, label: "pins" } : undefined;
  const drag = useEntryDrag("drive");
  return (
    <SidebarMenuItem {...drag.handlers} className={`group/fold ${drag.dim}`}>
      {drag.line}
      <PageRow to={paths.files()} label="Drive" icon={FolderClosed} fold={fold} />
      {fold && !folded && <DrivePins />}
    </SidebarMenuItem>
  );
}

// What you pinned in Drive, under Drive. A folder opens; a file opens its
// folder with the file selected. A pin whose entry is gone — trashed, or
// moved outside fog — stays, struck through, until it is restored or
// unpinned: silently dropping it would lose a restored file's pin.
function DrivePins() {
  const pins = useFilePins();
  const { unpin } = usePinActions();
  const location = useLocation();
  const closeSheet = useCloseSheet();
  const here = filesRelFromPath(location.pathname);
  const list = pins.data ?? [];
  if (list.length === 0) return null;
  return (
    <SidebarMenuSub aria-label="Pins">
      {list.map((p) => {
        const slash = p.path.lastIndexOf("/");
        const parent = slash < 0 ? "" : p.path.slice(0, slash);
        const to = p.kind === "dir" ? paths.files(p.path) : `${paths.files(parent)}?select=${encodeURIComponent(p.name)}`;
        const active = p.kind === "dir" && here === p.path;
        return (
          <SidebarMenuSubItem key={p.path} className="group/pin">
            {p.missing ? (
              <span
                className="block truncate rounded-md py-1.5 pl-2 pr-7 text-sm text-ink-faint line-through"
                title={`${p.path} — no longer there: in the Trash, or moved outside Drive. Restore it, or unpin it.`}
              >
                {p.name}
              </span>
            ) : (
              <SidebarMenuSubButton asChild isActive={active} className={`${ROW} pr-7`}>
                <Link to={to} title={p.path} aria-current={active ? "page" : undefined} onClick={closeSheet}>
                  <span>{p.name}</span>
                </Link>
              </SidebarMenuSubButton>
            )}
            <Hint text="Unpin">
              <button
                type="button"
                onClick={() => unpin.mutate(p.path)}
                aria-label={`Unpin ${p.name}`}
                className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded px-1 leading-none text-ink-muted opacity-0 transition-opacity hover:bg-hover hover:text-ink focus:opacity-100 group-hover/pin:opacity-100"
              >
                ×
              </button>
            </Hint>
          </SidebarMenuSubItem>
        );
      })}
    </SidebarMenuSub>
  );
}

// An entry an app asked for beside fog's own pages (fog-shell/1): it opens
// the app itself, on its own address, with the app's count for you.
function ShellRow({ app: a }: { app: ShellApp }) {
  const Icon = shellIcon(a.nav!.icon);
  const drag = useEntryDrag(`shell:${a.app}`);
  return (
    <SidebarMenuItem {...drag.handlers} className={drag.dim}>
      {drag.line}
      <SidebarMenuButton asChild tooltip={a.nav!.label} className={ROW}>
        <a href={a.nav!.url} target="_blank" rel="noreferrer">
          <NavIcon icon={Icon} />
          <span>{a.nav!.label}</span>
          <span className={END}>
            <Badge count={a.nav!.badge} label={`waiting in ${a.nav!.label}`} />
          </span>
        </a>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

// Maintenance: the work done on this box, as against how it is set up. Its
// badge counts the apps whose local patches wait for a deploy. It shows
// only once Maintenance is turned on (Settings › Server › Maintenance).
function MaintenanceRow() {
  const settings = useQuery(maintenanceSettingsQuery);
  if (!settings.data?.enabled) return null;
  return <MaintenanceRowOn />;
}

function MaintenanceRowOn() {
  const drift = useQuery({ ...driftQuery, refetchInterval: 60_000 });
  const pending = drift.data?.filter((d) => d.pending).length ?? 0;
  const drag = useEntryDrag("maintenance");
  return (
    <SidebarMenuItem {...drag.handlers} className={drag.dim}>
      {drag.line}
      <PageRow to={paths.maintenance} label="Maintenance" icon={Wrench}>
        <Badge count={pending} label="with patches waiting for a deploy" />
      </PageRow>
    </SidebarMenuItem>
  );
}

// The apps, straight in the sidebar, with the two facts worth a glyph: an
// update waiting and open errors. Not quite every app (lib/arrangement.ts):
// one another app depends on is on that app's page instead, one in a
// folder is under the folder's own heading, and one the person took out
// is out — all as arranged in Settings. The filter reads all of them. Starred apps (the star beside an app's
// state pill) lead the list, and are all that stays when it is folded. The
// heading opens Add app. Past a handful of apps a magnifier appears beside
// it — typing is faster than scrolling, but a box standing open all day is
// one more thing in a column that is meant to be read at a glance, so the
// box arrives only when the glass is clicked. The glass then slides left
// into the heading's icon slot and the heading itself becomes the box:
// borderless, in the row's own type. Escape, or a click anywhere else,
// slides it home. The glass stays when the list is folded — filtering a
// folded list shows nothing until you type, then only the matches, until
// the filter closes.
const FILTER_FROM = 8;

function AppRows({ apps, label = "Apps", note, folder }: {
  apps: AppStatus[];
  label?: string;
  /** A word after the name: where a filter's match is filed. */
  note?: (a: AppStatus) => string;
  /** The list these rows are ("" for Apps), when they can be dragged: not a filter's matches. */
  folder?: string;
}) {
  const closeSheet = useCloseSheet();
  const { pathname } = useLocation();
  const drag = useSidebarDrag();
  const starred = useStarredApps();
  const names = apps.map((a) => a.name);
  return (
    <SidebarMenuSub aria-label={label}>
      {apps.map((a) => {
        const to = paths.app(a.name);
        const active = pathname === to || pathname.startsWith(`${to}/`);
        const id = appRowId(a.name);
        return (
          <SidebarMenuSubItem
            key={a.name}
            {...(folder !== undefined ? drag.app(a, folder, names, starred.has(a.name)) : {})}
            className={drag.dragging(id) ? "opacity-40" : undefined}
          >
            {folder !== undefined && drag.line(id)}
            <SidebarMenuSubButton asChild isActive={active} className={ROW}>
              <NavLink to={to} onClick={closeSheet}>
                <span className="min-w-0 flex-1 truncate">
                  {a.name}
                  {note?.(a) && <span className="ml-1.5 text-[11px] font-normal text-ink-faint">{note(a)}</span>}
                </span>
                {a.updateAvailable && (
                  <span aria-label="update available" title="Update available" className="text-[10px] text-accent">
                    ▲
                  </span>
                )}
                <Badge count={a.openErrors ?? 0} hot label="open errors" />
                <StateDot app={a} />
              </NavLink>
            </SidebarMenuSubButton>
          </SidebarMenuSubItem>
        );
      })}
    </SidebarMenuSub>
  );
}

function SubNote({ tone = "text-ink-muted", children }: { tone?: string; children: React.ReactNode }) {
  return <p className={`py-1.5 pl-[34px] pr-2.5 text-cell group-data-[collapsible=icon]:hidden ${tone}`}>{children}</p>;
}

function AppList({ onFiltering }: { onFiltering: (on: boolean) => void }) {
  const apps = useApps({ refetchInterval: 15000 });
  const [q, setQ] = useState("");
  const [filtering, setFiltering] = useState(false);
  const root = useRef<HTMLLIElement>(null);
  const box = useRef<HTMLInputElement>(null);
  const glass = useRef<HTMLButtonElement>(null);
  const location = useLocation();
  const closeSheet = useCloseSheet();
  const [folded, toggleFold] = useSidebarFold("apps");
  // A filter is for finding the next app; it should not follow you into it.
  useEffect(() => {
    setQ("");
    setFiltering(false);
  }, [location.pathname]);
  // The glass opens the box and puts the cursor in it: one click, then type.
  useEffect(() => {
    if (filtering) box.current?.focus();
  }, [filtering]);
  // A press anywhere outside the heading and its list puts the glass back.
  // (A press inside — on a matching app — navigates, and that closes it.)
  useEffect(() => {
    if (!filtering) return;
    const onDown = (e: PointerEvent) => {
      if (root.current?.contains(e.target as Node)) return;
      setQ("");
      setFiltering(false);
    };
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [filtering]);

  const close = () => {
    setQ("");
    setFiltering(false);
  };

  const starred = useStarredApps();
  const prefs = useArrangement();
  const needle = filtering ? q.trim().toLowerCase() : "";
  useEffect(() => onFiltering(needle !== ""), [needle, onFiltering]);
  const layout = useMemo(() => layoutApps(apps.data ?? [], prefs, starred), [apps.data, prefs, starred]);
  // Starred apps lead, in the list's own order; the rest follow.
  const list = useMemo(() => {
    const lead = (l: AppStatus[]) => [...l.filter((a) => starred.has(a.name)), ...l.filter((a) => !starred.has(a.name))];
    // A filter finds any app, wherever it is filed and whether or not it
    // is in the list.
    if (needle) return lead(apps.data ?? []).filter((a) => a.name.toLowerCase().includes(needle));
    const ordered = lead(layout.main);
    // Folded, only the starred apps stay in view.
    return folded ? ordered.filter((a) => starred.has(a.name)) : ordered;
  }, [apps.data, layout, starred, needle, folded]);

  const canFilter = (apps.data?.length ?? 0) >= FILTER_FROM;
  // A folded list shows its starred apps, or the matches once something is
  // typed — never the whole list.
  const open = !folded || needle !== "";
  const onAdd = location.pathname === paths.newApp;
  const drag = useEntryDrag(APPS);
  const dragApps = useSidebarDrag();

  return (
    <>
      <SidebarMenuItem ref={root} {...drag.handlers} className={`group/fold ${drag.dim}`}>
        {drag.line}
        {/* The heading is the way in to Add app, with a + at its end. While
            the filter is open it fades out of sight and out of reach, keeping
            its place, and the box lies over it. */}
        <SidebarMenuButton
          asChild
          isActive={onAdd}
          tooltip="Apps: add an app"
          className={`${ROW} transition-[opacity,visibility] duration-200 ${filtering ? "invisible opacity-0" : ""} ${canFilter ? "pr-9" : ""} ${dragApps.intoOver("") ? INTO : ""}`}
          {...dragApps.into("")}
        >
          <Link to={paths.newApp} title="Add app" aria-hidden={filtering || undefined} onClick={closeSheet}>
            <NavIcon icon={LayoutGrid} folds />
            <span>Apps</span>
            <span aria-hidden className={`${END} text-[15px] leading-none ${onAdd ? "text-accent" : "text-ink-faint"}`}>
              +
            </span>
          </Link>
        </SidebarMenuButton>
        {!filtering && <FoldButton fold={{ folded, toggle: toggleFold, label: "apps" }} />}
        {canFilter && (
          <>
            <input
              id="app-filter"
              ref={box}
              value={q}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (e.key !== "Escape") return;
                close();
                glass.current?.focus();
              }}
              onBlur={(e) => {
                // Tabbing away closes it too; a press is the pointerdown's to judge.
                const next = e.relatedTarget as Node | null;
                if (next && !root.current?.contains(next)) close();
              }}
              placeholder="Filter apps…"
              aria-label="Filter apps"
              // Visibility transitions only on the way out. On the way in it must
              // flip at once: a field still mid-transition from hidden refuses
              // the focus() the glass hands it.
              className={`field-bare absolute left-8 right-0 top-0 h-8 bg-transparent pr-2.5 text-sm text-ink placeholder-ink-faint outline-none duration-200 group-data-[collapsible=icon]:hidden ${
                filtering ? "visible opacity-100 transition-opacity" : "invisible opacity-0 transition-[opacity,visibility]"
              }`}
            />
            <Hint text="Filter apps">
              <button
                ref={glass}
                type="button"
                onClick={() => (filtering ? close() : setFiltering(true))}
                aria-label="Filter apps"
                aria-expanded={filtering}
                aria-controls="app-filter"
                style={{ left: filtering ? "0px" : "calc(100% - 2rem)" }}
                className={`absolute top-0 flex h-8 w-8 items-center justify-center rounded-md leading-none transition-[left,color,background-color] duration-200 ease-out hover:bg-hover hover:text-ink motion-reduce:transition-none group-data-[collapsible=icon]:hidden ${
                  filtering ? "text-ink" : "text-ink-muted"
                }`}
              >
                <Search className={filtering ? "size-4" : "size-3.5"} aria-hidden />
              </button>
            </Hint>
          </>
        )}
        {!open ? (
          list.length > 0 && <AppRows apps={list} folder="" />
        ) : apps.isLoading ? (
          <SubNote>Loading apps…</SubNote>
        ) : apps.isError ? (
          <SubNote tone="text-warn">Couldn't load apps.</SubNote>
        ) : (apps.data ?? []).length === 0 ? (
          <SubNote>No apps yet.</SubNote>
        ) : list.length === 0 ? (
          // Every app filed under a heading of its own leaves this list
          // empty, which is not worth a line.
          needle !== "" && <SubNote>Nothing matches “{q.trim()}”.</SubNote>
        ) : (
          <AppRows apps={list} note={needle ? (a) => filedUnder(a, prefs) : undefined} folder={needle ? undefined : ""} />
        )}
      </SidebarMenuItem>
    </>
  );
}

// A folder: its name, and its apps under it. It starts
// folded — a folder is where apps go to be out of the way — and is opened
// by its heading, which is a fold and not a link: a folder has no page.
// Folded, it still says what can't wait: its apps' open errors on the
// heading, and the app you are on, so the sidebar never loses your place.
// Folded to icons the sidebar has no room for a heading that only folds.
function FolderSection({ folder, apps }: { folder: string; apps: AppStatus[] }) {
  // The stored fact is "opened": useSidebarFold remembers the ids that
  // differ from the default, and this group's default is folded.
  const [open, toggle] = useSidebarFold(`folder-open:${folder}`);
  const { pathname } = useLocation();
  const here = apps.filter((a) => pathname === paths.app(a.name) || pathname.startsWith(`${paths.app(a.name)}/`));
  const shown = open ? apps : here;
  const errors = apps.reduce((n, a) => n + (a.openErrors ?? 0), 0);
  const Icon = open ? FolderOpen : Folder;
  const drag = useEntryDrag(`folder:${folder}`);
  const dragApps = useSidebarDrag();
  return (
    <SidebarMenuItem {...drag.handlers} className={`group-data-[collapsible=icon]:hidden ${drag.dim}`}>
      {drag.line}
      <SidebarMenuButton
        onClick={toggle}
        aria-expanded={open}
        aria-label={`${folder}: ${open ? "hide" : "show"} its ${apps.length === 1 ? "app" : `${apps.length} apps`}`}
        className={`${ROW} ${dragApps.intoOver(folder) ? INTO : ""}`}
        {...dragApps.into(folder)}
      >
        <Icon className="opacity-80" aria-hidden />
        <span>{folder}</span>
        <span className={END}>
          <Badge count={errors} hot label={`open errors in ${folder}`} />
          {!open && <span className="text-[11px] tabular-nums text-ink-faint">{apps.length}</span>}
        </span>
      </SidebarMenuButton>
      {shown.length > 0 && <AppRows apps={shown} label={folder} folder={folder} />}
    </SidebarMenuItem>
  );
}

// Every peer, with its state dot, under a heading that opens the Connect
// page. A row selects that peer on the page's Peers tab — the same
// selection the map and the table share — so a peer in trouble is one
// click from its detail. With no peers yet the heading stands alone: it is
// still the way to the page where the first one is added.
function PeerList() {
  const fed = useQuery({
    ...federationQuery,
    staleTime: 30_000,
    refetchInterval: 30_000,
  });
  const location = useLocation();
  const [params] = useSearchParams();
  const closeSheet = useCloseSheet();
  const peers = fed.data?.peers ?? [];
  const onPage = location.pathname === paths.federation;
  const [folded, toggle] = useSidebarFold("connect");
  const fold = peers.length > 0 ? { folded, toggle, label: "peers" } : undefined;
  const drag = useEntryDrag("connect");
  return (
    <SidebarMenuItem {...drag.handlers} className={`group/fold ${drag.dim}`}>
      {drag.line}
      <SidebarMenuButton asChild isActive={onPage && !params.get("peer")} tooltip="Connect" className={ROW}>
        <Link to={paths.federation} onClick={closeSheet}>
          <NavIcon icon={Network} folds={!!fold} />
          <span>Connect</span>
        </Link>
      </SidebarMenuButton>
      {fold && <FoldButton fold={fold} />}
      {!folded && peers.length > 0 && (
        <SidebarMenuSub aria-label="Peers">
          {peers.map((p) => {
            const on = onPage && params.get("peer") === String(p.id);
            return (
              <SidebarMenuSubItem key={p.id}>
                <SidebarMenuSubButton asChild isActive={on} className={ROW}>
                  <Link to={paths.federationView("peers", { peer: String(p.id) })} title={stateWord(p)} onClick={closeSheet}>
                    <span className="min-w-0 flex-1 truncate">{peerLabel(p)}</span>
                    <Dot tone={peerTone(p)} />
                  </Link>
                </SidebarMenuSubButton>
              </SidebarMenuSubItem>
            );
          })}
        </SidebarMenuSub>
      )}
    </SidebarMenuItem>
  );
}
