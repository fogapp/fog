// The apps you starred, remembered in this browser like the sidebar's folds.
// One store for every component that reads it, so starring on an app's page
// moves the app to the top of the sidebar at once.

import { useCallback, useSyncExternalStore } from "react";

const KEY = "fog.apps.starred";

let cache: Set<string> | null = null;
const listeners = new Set<() => void>();

function read(): Set<string> {
  if (cache) return cache;
  let ids: string[] = [];
  try {
    const parsed = JSON.parse(localStorage.getItem(KEY) ?? "[]");
    if (Array.isArray(parsed)) ids = parsed.filter((x): x is string => typeof x === "string");
  } catch {
    /* private mode, or garbage */
  }
  cache = new Set(ids);
  return cache;
}

function write(next: Set<string>) {
  cache = next;
  try {
    localStorage.setItem(KEY, JSON.stringify([...next]));
  } catch {
    /* private mode: the star lasts until reload */
  }
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  // Another tab starring an app shows here too.
  const onStorage = (e: StorageEvent) => {
    if (e.key !== KEY) return;
    cache = null;
    l();
  };
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(l);
    window.removeEventListener("storage", onStorage);
  };
}

export function useStarredApps(): Set<string> {
  return useSyncExternalStore(subscribe, read);
}

export function useStar(name: string): [starred: boolean, toggle: () => void] {
  const starred = useStarredApps().has(name);
  const toggle = useCallback(() => {
    const next = new Set(read());
    if (next.has(name)) next.delete(name);
    else next.add(name);
    write(next);
  }, [name]);
  return [starred, toggle];
}
