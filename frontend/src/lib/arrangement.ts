// A person's arrangement of the sidebar, which Home follows: the order of
// its entries, what was taken out, the folders, and which app is in which.
// It is theirs (Settings › Preferences › Sidebar), kept on their account.
//
// Everything starts where it would be with nothing arranged: fog's pages
// in their usual order, an app in the folder it prescribes (AppSpec.folder)
// or in the Apps list, and an app another depends on out of the list. The
// preference records only what the person changed from that, so an app
// installed tomorrow lands where it prescribes without anyone arranging it,
// and an entry naming something that is gone is simply not shown.
//
// This file is both halves: laying an arrangement out (the sidebar and
// Home read layoutApps and topEntries, so the two cannot disagree), and
// the edits the settings page makes, each a pure function from one
// arrangement to the next.
//
// Two things outrank an arrangement. A starred app is always in the Apps
// list: a star says "keep this in front of me" from the app's own page.
// And nothing here removes an app from search: the palette and the
// sidebar's filter read the whole list.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put, type AppStatus, type SidebarPrefs } from "../api";

export type Arrangement = SidebarPrefs;

const EMPTY: Arrangement = { order: [], hidden: [], shown: [], folders: [], placed: {}, appOrder: [] };

const arrangementKey = ["people", "me", "sidebar"] as const;

const arrangementQuery = {
  queryKey: arrangementKey,
  queryFn: () => get<Arrangement>("/api/people/me/sidebar"),
  staleTime: 5 * 60_000,
};

// The person's arrangement, or nothing arranged until it has loaded (and
// if it can't be).
export function useArrangement(): Arrangement {
  return useQuery(arrangementQuery).data ?? EMPTY;
}

// Whether the person's own arrangement has arrived. An edit made before
// it has would be made to the empty one, and saving that would wipe theirs.
export function useArrangementReady(): boolean {
  return useQuery(arrangementQuery).data !== undefined;
}

// Saving applies at once and everywhere: the sidebar re-lays itself out as
// the change is made, and goes back if the server refuses it.
export function useSaveArrangement() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (next: Arrangement) => put<Arrangement>("/api/people/me/sidebar", next),
    onMutate: async (next) => {
      await qc.cancelQueries({ queryKey: arrangementKey });
      const before = qc.getQueryData<Arrangement>(arrangementKey);
      qc.setQueryData(arrangementKey, next);
      return { before };
    },
    onError: (_e, _next, ctx) => qc.setQueryData(arrangementKey, ctx?.before),
    onSettled: () => qc.invalidateQueries({ queryKey: arrangementKey }),
  });
}

// ---- keys ----

// The sidebar's entries below Home. A page is its own name; the rest carry
// what they are.
export const APPS = "apps";
const PAGES = ["inbox", "drive", "docs", "connect", "maintenance"] as const;
const folderKey = (name: string) => `folder:${name}`;
const shellKey = (app: string) => `shell:${app}`;
const appKey = (name: string) => `app:${name}`;
export const folderOfKey = (key: string) => (key.startsWith("folder:") ? key.slice(7) : undefined);
export const isPageKey = (key: string) => (PAGES as readonly string[]).includes(key) || key.startsWith("shell:");

// ---- where an app is ----

export function isDependency(a: AppStatus): boolean {
  return (a.dependencyOf?.length ?? 0) > 0;
}

// The folder an app is in ("" for the Apps list): where the person put it,
// or where it prescribes.
export function placeOf(a: AppStatus, arr: Arrangement): string {
  return a.name in arr.placed ? arr.placed[a.name] : (a.folder ?? "");
}

// Whether the app is listed: what the person said, or else every app but
// a dependency.
export function appListed(a: AppStatus, arr: Arrangement): boolean {
  if (arr.hidden.includes(appKey(a.name))) return false;
  if (arr.shown.includes(a.name)) return true;
  return !isDependency(a);
}

// Every folder there is, by name: the person's own, and each one an
// installed app is in. By name, until topEntries orders them.
export function folderNames(apps: AppStatus[], arr: Arrangement): string[] {
  const names = new Set(arr.folders);
  for (const a of apps) {
    const f = placeOf(a, arr);
    if (f) names.add(f);
  }
  return [...names].sort((a, b) => a.localeCompare(b));
}

// The apps in the person's order: the ones they ordered, then the rest by
// name. Within the Apps list or a folder, apps keep this order.
export function orderedApps(apps: AppStatus[], arr: Arrangement): AppStatus[] {
  const at = new Map(arr.appOrder.map((n, i) => [n, i]));
  return [...apps].sort((a, b) => {
    const ia = at.get(a.name), ib = at.get(b.name);
    if (ia !== undefined && ib !== undefined) return ia - ib;
    if (ia !== undefined) return -1;
    if (ib !== undefined) return 1;
    return a.name.localeCompare(b.name);
  });
}

// ---- the top level ----

// What the sidebar has to offer besides apps, which the caller knows and
// an arrangement doesn't: the apps that asked for an entry of their own,
// and whether Maintenance is turned on.
export interface Offered {
  shell: string[];
  maintenance: boolean;
}

// Every entry below Home, in the person's order, hidden ones included.
// One they never placed keeps its usual place: after whatever it usually
// follows.
export function topEntries(apps: AppStatus[], arr: Arrangement, offered: Offered): string[] {
  const usual = [
    "inbox", ...offered.shell.map(shellKey), "drive", "docs",
    APPS, ...folderNames(apps, arr).map(folderKey),
    "connect", ...(offered.maintenance ? ["maintenance"] : []),
  ];
  const present = new Set(usual);
  const out = arr.order.filter((k, i) => present.has(k) && arr.order.indexOf(k) === i);
  usual.forEach((k, i) => {
    if (out.includes(k)) return;
    // After the nearest entry it usually follows that already has a place.
    for (let j = i - 1; j >= 0; j--) {
      const at = out.indexOf(usual[j]);
      if (at >= 0) {
        out.splice(at + 1, 0, k);
        return;
      }
    }
    out.unshift(k);
  });
  return out;
}

export const entryHidden = (key: string, arr: Arrangement) => key !== APPS && arr.hidden.includes(key);

// ---- the apps ----

export interface AppLayout {
  // The Apps list, in order.
  main: AppStatus[];
  // Each folder in view, in the order given (by name unless a caller
  // orders them with topEntries), with its apps. One may be empty.
  sections: { folder: string; apps: AppStatus[] }[];
  // Installed and in neither: taken out, a dependency nobody added, or in
  // a folder that is hidden.
  hidden: AppStatus[];
}

export function layoutApps(apps: AppStatus[], arr: Arrangement, starred: ReadonlySet<string> = new Set()): AppLayout {
  const out: AppLayout = { main: [], sections: [], hidden: [] };
  const byFolder = new Map<string, AppStatus[]>();
  for (const f of folderNames(apps, arr)) {
    if (!entryHidden(folderKey(f), arr)) byFolder.set(f, []);
  }
  for (const a of orderedApps(apps, arr)) {
    const folder = placeOf(a, arr);
    if (starred.has(a.name)) out.main.push(a);
    else if (!appListed(a, arr)) out.hidden.push(a);
    else if (!folder) out.main.push(a);
    else if (byFolder.has(folder)) byFolder.get(folder)!.push(a);
    else out.hidden.push(a);
  }
  out.sections = [...byFolder.entries()].map(([folder, apps]) => ({ folder, apps }));
  return out;
}

// The folders in view in the sidebar's own order, for a caller that shows
// them one after another (Home).
export function orderedSections(layout: AppLayout, top: string[]): AppLayout["sections"] {
  const at = (f: string) => top.indexOf(folderKey(f));
  return [...layout.sections].sort((a, b) => at(a.folder) - at(b.folder));
}

// The words that say where an app is filed when it is not in view, for
// search results: "for hook", "Infrastructure".
export function filedUnder(a: AppStatus, arr: Arrangement): string {
  if (isDependency(a) && !arr.shown.includes(a.name)) return `for ${a.dependencyOf!.join(", ")}`;
  return placeOf(a, arr);
}

// Every folder an installed app prescribes, for the folder field on an
// app's Config: the server's folders, not any one person's.
export function prescribedFolders(apps: AppStatus[]): string[] {
  return [...new Set(apps.map((a) => a.folder).filter((f): f is string => !!f))].sort((a, b) => a.localeCompare(b));
}

// ---- edits ----
//
// Each returns the next arrangement and leaves the one given alone.

const without = <T,>(list: T[], x: T) => list.filter((y) => y !== x);

// Moves a top-level entry to just before another, or to the end.
export function moveEntry(arr: Arrangement, top: string[], key: string, before?: string): Arrangement {
  const order = without(top, key);
  const at = before === undefined ? -1 : order.indexOf(before);
  order.splice(at < 0 ? order.length : at, 0, key);
  return { ...arr, order };
}

export function setEntryHidden(arr: Arrangement, key: string, hidden: boolean): Arrangement {
  const rest = without(arr.hidden, key);
  return { ...arr, hidden: hidden ? [...rest, key] : rest };
}

// Lists an app or takes it out, recording it only where that differs from
// what the app would do by itself.
export function setAppListed(arr: Arrangement, a: AppStatus, listed: boolean): Arrangement {
  const hidden = without(arr.hidden, appKey(a.name));
  const shown = without(arr.shown, a.name);
  const usual = !isDependency(a);
  if (listed === usual) return { ...arr, hidden, shown };
  return listed ? { ...arr, hidden, shown: [...shown, a.name] } : { ...arr, hidden: [...hidden, appKey(a.name)], shown };
}

// Puts an app in a folder ("" for the Apps list), just before another app
// there or at its end.
export function moveApp(arr: Arrangement, apps: AppStatus[], name: string, folder: string, before?: string): Arrangement {
  const placed = { ...arr.placed, [name]: folder };
  const next = { ...arr, placed };
  const order = orderedApps(apps, arr).map((a) => a.name).filter((n) => n !== name);
  let at = before === undefined ? -1 : order.indexOf(before);
  if (at < 0) {
    // After the last app already there, so it reads as the end of that
    // list whatever follows it in the whole order.
    const there = apps.filter((a) => a.name !== name && placeOf(a, next) === folder).map((a) => order.indexOf(a.name));
    at = there.length ? Math.max(...there) + 1 : order.length;
  }
  order.splice(at, 0, name);
  return { ...next, appOrder: order };
}

// Why a folder can't have this name, or "".
export function folderNameProblem(name: string, taken: string[]): string {
  const n = name.trim();
  if (!n) return "A folder needs a name.";
  if ([...n].length > 32) return "That is longer than 32 characters.";
  if (n.includes("/")) return "A folder's name can't hold a slash.";
  if (taken.some((t) => t.toLowerCase() === n.toLowerCase())) return `There is already a folder named ${n}.`;
  return "";
}

// A new, empty folder, after the last one.
export function addFolder(arr: Arrangement, top: string[], name: string): Arrangement {
  const n = name.trim();
  const lastFolder = top.map((k, i) => (folderOfKey(k) !== undefined || k === APPS ? i : -1)).reduce((a, b) => Math.max(a, b), -1);
  const order = [...top];
  order.splice(lastFolder + 1, 0, folderKey(n));
  return { ...arr, folders: [...arr.folders, n], order };
}

// A folder under a new name, with everything in it. The apps that were
// there because they prescribe it are placed in it now, so they follow.
export function renameFolder(arr: Arrangement, apps: AppStatus[], top: string[], from: string, to: string): Arrangement {
  const n = to.trim();
  const placed = { ...arr.placed };
  for (const [app, f] of Object.entries(placed)) if (f === from) placed[app] = n;
  for (const a of apps) if (placeOf(a, arr) === from) placed[a.name] = n;
  const swap = (k: string) => (k === folderKey(from) ? folderKey(n) : k);
  return {
    ...arr, placed,
    folders: [...without(arr.folders, from), n],
    order: top.map(swap),
    hidden: arr.hidden.map(swap),
  };
}

// Removes a folder. Its apps go to the Apps list; none is hidden or lost.
export function removeFolder(arr: Arrangement, apps: AppStatus[], name: string): Arrangement {
  const placed = { ...arr.placed };
  for (const [app, f] of Object.entries(placed)) if (f === name) delete placed[app];
  for (const a of apps) if (placeOf(a, arr) === name) placed[a.name] = "";
  return {
    ...arr, placed,
    folders: without(arr.folders, name),
    order: without(arr.order, folderKey(name)),
    hidden: without(arr.hidden, folderKey(name)),
  };
}

export const nothingArranged = (arr: Arrangement) =>
  arr.order.length + arr.hidden.length + arr.shown.length + arr.folders.length + arr.appOrder.length + Object.keys(arr.placed).length === 0;

export const UNARRANGED: Arrangement = EMPTY;
