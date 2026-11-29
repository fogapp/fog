// ⌘K for fog's command palette (./palette). A file of its own: a hook
// beside components would break React's fast refresh.
import { useEffect } from "react"

/** ⌘K / Ctrl+K toggles the palette, anywhere in the page (a text field too). */
function usePaletteHotkey(toggle: () => void, key = "k") {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === key) {
        e.preventDefault()
        toggle()
      }
    }
    document.addEventListener("keydown", onKey)
    return () => document.removeEventListener("keydown", onKey)
  }, [toggle, key])
}

export { usePaletteHotkey }
