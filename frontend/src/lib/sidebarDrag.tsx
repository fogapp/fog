// Rearranging the sidebar in place: an entry below Home drags to another
// place among the entries, and an app drags to another place in its list,
// into another folder, or onto a folder's heading (or the Apps heading) to
// go to the end of it. Each drop is the same edit Settings › Preferences ›
// Sidebar makes (moveEntry, moveApp in lib/arrangement.ts), saved at once.
//
// While a row is dragged the browser carries a translucent copy of it, the
// row itself dims, and a line shows where it will land — or, dropped onto
// a heading, the heading lights up.
//
// Off where it would mislead or can't work: the sidebar folded to icons,
// the phone's sheet (touch has no HTML drag), the app filter open (its
// matches are not the arrangement), and the person's arrangement not yet
// loaded (an edit to the empty one would replace theirs). Settings ›
// Sidebar has buttons for every move, for the keyboard.

import { createContext, useCallback, useContext, useMemo, useState, type DragEvent, type ReactNode } from "react";
import type { AppStatus } from "../api";
import { moveApp, moveEntry, type Arrangement } from "./arrangement";

type Drag = { entry: string } | { app: string; starred: boolean };
type Over = { line: string; after: boolean } | { into: string };

type Handlers = { onDragOver: (e: DragEvent) => void; onDrop: (e: DragEvent) => void };

export interface SidebarDrag {
  enabled: boolean;
  /** For an entry's row (its <li>): drag it, and drop entries around it. */
  entry: (key: string) => Partial<Handlers> & { draggable?: boolean; onDragStart?: (e: DragEvent) => void; onDragEnd?: () => void };
  /** For an app's row: drag it, and drop apps around it, in `folder` ("" for the Apps list), whose rows in view are `shown`. */
  app: (a: AppStatus, folder: string, shown: string[], starred: boolean) => Partial<Handlers> & { draggable?: boolean; onDragStart?: (e: DragEvent) => void; onDragEnd?: () => void };
  /** For a list's heading: an app dropped on it goes to the list's end. */
  into: (folder: string) => Partial<Handlers>;
  /** Whether this row is the one being dragged. */
  dragging: (id: string) => boolean;
  /** The drop line for a row, when the drop would land beside it. */
  line: (id: string) => ReactNode;
  /** Whether an app dropped now would go into this list. */
  intoOver: (folder: string) => boolean;
  /** For the whole nav: clears the mark over anything that takes no drop. */
  container: { onDragOver: (e: DragEvent) => void; onDragLeave: (e: DragEvent) => void; onDrop: (e: DragEvent) => void };
}

const Off: SidebarDrag = {
  enabled: false,
  entry: () => ({}),
  app: () => ({}),
  into: () => ({}),
  dragging: () => false,
  line: () => null,
  intoOver: () => false,
  container: { onDragOver: () => {}, onDragLeave: () => {}, onDrop: () => {} },
};

const Ctx = createContext<SidebarDrag>(Off);

export const useSidebarDrag = () => useContext(Ctx);

export const appRowId = (name: string) => `app:${name}`;

function sameOver(a: Over | null, b: Over | null): boolean {
  if (!a || !b) return a === b;
  if ("into" in a || "into" in b) return "into" in a && "into" in b && a.into === b.into;
  return a.line === b.line && a.after === b.after;
}

// Which half of the row the pointer is over decides the side it lands on.
const lowerHalf = (e: DragEvent) => {
  const r = e.currentTarget.getBoundingClientRect();
  return e.clientY > r.top + r.height / 2;
};

// The browser draws the dragged copy from the element as it is painted, and
// a row has no background of its own: for that moment it wears the
// sidebar's, so the copy reads as the menu item and not loose words.
function dragImage(e: DragEvent, el: Element | null) {
  if (!(el instanceof HTMLElement)) return;
  const surface = el.closest(".bg-sidebar");
  const bg = surface ? getComputedStyle(surface).backgroundColor : "";
  const was = { background: el.style.background, borderRadius: el.style.borderRadius };
  el.style.background = bg;
  el.style.borderRadius = "6px";
  const r = el.getBoundingClientRect();
  e.dataTransfer.setDragImage(el, e.clientX - r.left, e.clientY - r.top);
  setTimeout(() => Object.assign(el.style, was), 0);
}

export function SidebarDragProvider({ enabled, arrangement, apps, top, shown, onMove, children }: {
  enabled: boolean;
  arrangement: Arrangement;
  apps: AppStatus[];
  /** Every entry below Home in order, hidden ones included (topEntries). */
  top: string[];
  /** The entries in view, in order. */
  shown: string[];
  onMove: (next: Arrangement) => void;
  children: ReactNode;
}) {
  const [drag, setDrag] = useState<Drag | null>(null);
  const [over, setOverNow] = useState<Over | null>(null);
  // dragover fires many times a second: the sidebar redraws only when the
  // mark actually moves.
  const setOver = useCallback((next: Over | null) => setOverNow((was) => (sameOver(was, next) ? was : next)), []);

  const value = useMemo<SidebarDrag>(() => {
    if (!enabled) return Off;
    const end = () => {
      setDrag(null);
      setOver(null);
    };
    const start = (e: DragEvent, d: Drag, image: Element | null) => {
      e.stopPropagation();
      e.dataTransfer.effectAllowed = "move";
      // Firefox starts a drag only with data; what it is matters to no one
      // outside the sidebar.
      e.dataTransfer.setData("text/plain", "entry" in d ? d.entry : d.app);
      dragImage(e, image);
      setDrag(d);
    };
    return {
      enabled: true,
      entry: (key) => ({
        draggable: true,
        onDragStart: (e) => {
          // A pin under Drive or a peer under Connect is a link of its own,
          // not a handle for the entry above it.
          if ((e.target as Element).closest?.('[data-sidebar="menu-sub"]')) return;
          start(e, { entry: key }, e.currentTarget.querySelector('[data-sidebar="menu-button"]'));
        },
        onDragEnd: end,
        onDragOver: (e) => {
          if (!drag || !("entry" in drag)) return;
          e.preventDefault();
          e.stopPropagation();
          if (drag.entry === key) return setOver(null);
          setOver({ line: key, after: lowerHalf(e) });
        },
        onDrop: (e) => {
          if (!drag || !("entry" in drag)) return;
          e.preventDefault();
          e.stopPropagation();
          if (drag.entry !== key) {
            const rest = shown.filter((k) => k !== drag.entry);
            const i = rest.indexOf(key);
            onMove(moveEntry(arrangement, top, drag.entry, lowerHalf(e) ? rest[i + 1] : key));
          }
          end();
        },
      }),
      app: (a, folder, list, starred) => {
        // A starred app is always in the Apps list: a folder can't take it.
        const takes = (d: Drag | null): d is { app: string; starred: boolean } =>
          !!d && "app" in d && (folder === "" || !d.starred);
        return {
          draggable: true,
          onDragStart: (e) => start(e, { app: a.name, starred }, e.currentTarget.querySelector('[data-sidebar="menu-sub-button"]')),
          onDragEnd: end,
          onDragOver: (e) => {
            if (!takes(drag)) return;
            e.preventDefault();
            e.stopPropagation();
            if (drag.app === a.name) return setOver(null);
            setOver({ line: appRowId(a.name), after: lowerHalf(e) });
          },
          onDrop: (e) => {
            if (!takes(drag)) return;
            e.preventDefault();
            e.stopPropagation();
            if (drag.app !== a.name) {
              const rest = list.filter((n) => n !== drag.app);
              const i = rest.indexOf(a.name);
              onMove(moveApp(arrangement, apps, drag.app, folder, lowerHalf(e) ? rest[i + 1] : a.name));
            }
            end();
          },
        };
      },
      into: (folder) => {
        const takes = (d: Drag | null): d is { app: string; starred: boolean } =>
          !!d && "app" in d && (folder === "" || !d.starred);
        return {
          onDragOver: (e) => {
            if (!takes(drag)) return;
            e.preventDefault();
            e.stopPropagation();
            setOver({ into: folder });
          },
          onDrop: (e) => {
            if (!takes(drag)) return;
            e.preventDefault();
            e.stopPropagation();
            onMove(moveApp(arrangement, apps, drag.app, folder));
            end();
          },
        };
      },
      dragging: (id) => !!drag && ("entry" in drag ? drag.entry === id : appRowId(drag.app) === id),
      line: (id) =>
        over && "line" in over && over.line === id ? (
          <span
            aria-hidden
            className={`pointer-events-none absolute inset-x-1 z-10 h-0.5 rounded-full bg-accent ${over.after ? "-bottom-px" : "-top-px"}`}
          />
        ) : null,
      intoOver: (folder) => !!over && "into" in over && over.into === folder,
      container: {
        // Reached only over what takes no drop: every target stops it.
        onDragOver: () => setOver(null),
        onDragLeave: (e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(null);
        },
        onDrop: end,
      },
    };
  }, [enabled, drag, over, setOver, arrangement, apps, top, shown, onMove]);

  // Over anything in the nav that takes no drop, no line shows.
  return (
    <Ctx.Provider value={value}>
      <div className="contents" {...value.container}>
        {children}
      </div>
    </Ctx.Provider>
  );
}

// An entry's row: what its <li> spreads, whether it is the one being
// dragged, and its drop line.
export function useEntryDrag(key: string) {
  const d = useSidebarDrag();
  return { handlers: d.entry(key), dim: d.dragging(key) ? "opacity-40" : "", line: d.line(key) };
}

