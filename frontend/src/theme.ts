import { useSyncExternalStore } from "react";
import { isThemeId, type ThemeId } from "./themes.generated";

// Appearance is a per-browser preference, not server state: fog is
// single-operator, but one operator can sit at a bright desk and a dark
// bedroom on the same account. "system" is one of the choices and stays
// live — it follows the OS the moment the OS changes, without a reload.
//
// Two things are remembered: which mode (system / light / dark / contrast),
// and which palette each mode wears. The document carries both as data
// attributes, so CSS needs one pair of selectors and never has to reason
// about "system" itself. Out of the box fog is light and wears Graphite; the
// dark slot defaults to Fog. The boot script (public/theme-boot.js) repeats
// these defaults, so change them there too.
//
// Contrast is a light page beside a dark sidebar, both from one palette.
// To the document it is light (data-theme="light", the contrast slot's
// palette), so everything that asks "light or dark?" gets light; the
// sidebar alone re-declares itself dark with the same pair of attributes
// (useSidebarTheme), the way a swatch on the Appearance page does.

export type ThemePref = "system" | "light" | "dark" | "contrast";
/** What the page is painted in: what CSS and anything colour-aware asks about. */
export type Theme = "light" | "dark";
/** The mode in force once "system" is resolved: the slot a palette is kept under. */
export type Look = "light" | "dark" | "contrast";
export type Palettes = Record<Look, ThemeId>;

const KEY = "fog.theme";
const paletteKey = (t: Look) => `fog.palette.${t}`;
const LOOKS: Look[] = ["light", "dark", "contrast"];
const DEFAULT_PREF: ThemePref = "light";
const DEFAULT_PALETTE: Palettes = { light: "graphite", dark: "fog", contrast: "graphite" };
const query = () => window.matchMedia("(prefers-color-scheme: light)");

function readPref(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    return v === "light" || v === "dark" || v === "contrast" || v === "system" ? v : DEFAULT_PREF;
  } catch {
    return DEFAULT_PREF;
  }
}

function readPalette(t: Look): ThemeId {
  try {
    const v = localStorage.getItem(paletteKey(t));
    return isThemeId(v) ? v : DEFAULT_PALETTE[t];
  } catch {
    return DEFAULT_PALETTE[t];
  }
}

function resolve(pref: ThemePref): Look {
  if (pref !== "system") return pref;
  return query().matches ? "light" : "dark";
}

const themeOf = (look: Look): Theme => (look === "contrast" ? "light" : look);
const readPalettes = (): Palettes => ({ light: readPalette("light"), dark: readPalette("dark"), contrast: readPalette("contrast") });

// The browser chrome's colour follows the ground, whatever palette it is —
// read back from the stylesheet rather than kept as a second table here.
function paintChrome(theme: Theme) {
  const meta = document.querySelector('meta[name="theme-color"]');
  if (!meta) return;
  const ground = getComputedStyle(document.documentElement).getPropertyValue("--color-fog-950").trim();
  meta.setAttribute("content", ground || (theme === "light" ? "#f9f9f9" : "#0d1116"));
}

function paint(look: Look, palette: ThemeId) {
  const theme = themeOf(look);
  document.documentElement.dataset.theme = theme;
  document.documentElement.dataset.palette = palette;
  // Next frame: in development the stylesheet may still be on its way in
  // when this module first runs, and the ground would read back empty.
  requestAnimationFrame(() => paintChrome(theme));
}

const listeners = new Set<() => void>();
let pref = readPref();
let palettes: Palettes = readPalettes();

function announce() {
  paint(resolve(pref), palettes[resolve(pref)]);
  for (const l of listeners) l();
}

function setTheme(next: ThemePref) {
  pref = next;
  try {
    localStorage.setItem(KEY, next);
  } catch {
    // Private-mode browsers still get the theme, just not the memory of it.
  }
  announce();
}

function setPalette(mode: Look, id: ThemeId) {
  palettes = { ...palettes, [mode]: id };
  try {
    localStorage.setItem(paletteKey(mode), id);
  } catch {
    // As above.
  }
  announce();
}

function subscribe(onChange: () => void) {
  listeners.add(onChange);
  const mq = query();
  // Only matters while the preference is "system", but staying subscribed is
  // cheaper than tearing the listener down every time the choice changes.
  const onSystem = () => announce();
  // Another tab changing the preference should not leave this one stale.
  const onStorage = (e: StorageEvent) => {
    if (e.key === null || e.key === KEY || e.key.startsWith("fog.palette.")) {
      pref = readPref();
      palettes = readPalettes();
      announce();
    }
  };
  mq.addEventListener("change", onSystem);
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(onChange);
    mq.removeEventListener("change", onSystem);
    window.removeEventListener("storage", onStorage);
  };
}

// The boot script in index.html painted before first paint from the same
// storage; this repeats it so the theme-color meta reflects the palette too.
paint(resolve(pref), palettes[resolve(pref)]);

export function useTheme(): {
  pref: ThemePref;
  /** Light or dark: what the page is painted in. Contrast's page is light. */
  theme: Theme;
  /** The mode in force, with "system" resolved. */
  look: Look;
  palettes: Palettes;
  setTheme: (p: ThemePref) => void;
  setPalette: (mode: Look, id: ThemeId) => void;
} {
  const snapshot = useSyncExternalStore(
    subscribe,
    () => [pref, resolve(pref), ...LOOKS.map((l) => palettes[l])].join(":"),
    () => [DEFAULT_PREF, DEFAULT_PREF, ...LOOKS.map((l) => DEFAULT_PALETTE[l])].join(":"),
  );
  const [p, look, light, dark, contrast] = snapshot.split(":") as [ThemePref, Look, ThemeId, ThemeId, ThemeId];
  return { pref: p, theme: themeOf(look), look, palettes: { light, dark, contrast }, setTheme, setPalette };
}

// The attributes that make the sidebar dark while the page is light: put
// them on the element that paints the sidebar's surface. Empty in every
// other mode, where the sidebar wears what the page wears.
export function useSidebarTheme(): { "data-theme"?: Theme; "data-palette"?: ThemeId } {
  const { look, palettes } = useTheme();
  return look === "contrast" ? { "data-theme": "dark", "data-palette": palettes.contrast } : {};
}
