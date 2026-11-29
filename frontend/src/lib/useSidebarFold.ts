// Which of the sidebar's groups — Drive's pins, Apps, Connect's peers,
// Settings' areas — you folded away, remembered in this browser so the
// sidebar comes back the way you left it.

import { useCallback, useState } from "react";

const KEY = "fog.sidebar.folded";

function load(): Set<string> {
  try {
    const raw = localStorage.getItem(KEY);
    if (raw) {
      const ids = JSON.parse(raw);
      if (Array.isArray(ids)) return new Set(ids.filter((x): x is string => typeof x === "string"));
    }
  } catch {
    /* private mode, or garbage */
  }
  return new Set();
}

export function useSidebarFold(id: string): [folded: boolean, toggle: () => void] {
  const [folded, setFolded] = useState(() => load().has(id));
  const toggle = useCallback(() => {
    // Read the stored set afresh: the other groups write to it too.
    const ids = load();
    const next = !ids.has(id);
    if (next) ids.add(id);
    else ids.delete(id);
    try {
      localStorage.setItem(KEY, JSON.stringify([...ids]));
    } catch {
      /* private mode: the fold lasts until reload */
    }
    setFolded(next);
  }, [id]);
  return [folded, toggle];
}
