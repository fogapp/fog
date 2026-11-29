// fog's hints: shadcn's tooltip on a control, the same way in every app.
// Owned by fog-ui, not upstream.
//
// A Hint shows on hover and on keyboard focus (a native title= does neither
// for a keyboard, nor on touch, and arrives late in the browser's own look).
// It is for what a control does when the control shows only an icon; the
// control keeps its own accessible name (aria-label), so the hint adds a
// visible label rather than being the only one.
//
// Radix tooltips need a provider above them. HintProvider at the app's root
// sets one delay for every hint; a Hint with none above it (a test, a page
// outside the shell) brings its own, so nothing has to remember to wrap.
import * as React from "react"
import { createContext, useContext, useRef, useState, type ReactNode } from "react"
import { cn } from "cn"
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/fog-ui/ui/tooltip"

const Provided = createContext(false)

// A hint opens on focus only when the person moved focus there with Tab.
// Focus put on a control (a dialog opening onto its ✕, a menu closing back
// onto its button) or following a click shows nothing; otherwise the
// dialog's first Escape closed the hint instead of the dialog.
let tabbedAt = 0
if (typeof window !== "undefined") {
  window.addEventListener("keydown", (e) => { if (e.key === "Tab") tabbedAt = Date.now() }, true)
  window.addEventListener("pointerdown", () => { tabbedAt = 0 }, true)
}
const tabbedJustNow = () => Date.now() - tabbedAt < 1000

/** Once at the app's root: how long a pointer rests before a hint shows. */
function HintProvider({ delayDuration = 300, children }: { delayDuration?: number; children: ReactNode }) {
  return (
    <TooltipProvider delayDuration={delayDuration}>
      <Provided.Provider value>{children}</Provided.Provider>
    </TooltipProvider>
  )
}

/**
 * A hint on one control. `children` is the control itself (a button, a
 * link), which must take a ref and pass on its props. No `text`, no hint:
 * the control renders as it is.
 */
function Hint({
  text,
  side = "top",
  align = "center",
  className,
  children,
}: {
  text?: ReactNode
  side?: "top" | "right" | "bottom" | "left"
  align?: "start" | "center" | "end"
  /** For the hint's bubble. It already sits above dialogs and menus. */
  className?: string
  children: React.ReactElement
}) {
  const provided = useContext(Provided)
  const [open, setOpen] = useState(false)
  // Typed as a button for TooltipTrigger; any element works, it is only asked :hover.
  const trigger = useRef<HTMLButtonElement>(null)
  if (text === undefined || text === null || text === false || text === "") return children
  const hint = (
    <Tooltip
      open={open}
      onOpenChange={(next) => {
        // Radix asks to open on hover and on any focus; take the focus only from Tab.
        if (next && !trigger.current?.matches(":hover") && !tabbedJustNow()) return
        setOpen(next)
      }}
    >
      <TooltipTrigger ref={trigger} asChild>{children}</TooltipTrigger>
      <TooltipContent side={side} align={align} className={cn("z-[100] max-w-xs", className)}>
        {text}
      </TooltipContent>
    </Tooltip>
  )
  return provided ? hint : <HintProvider>{hint}</HintProvider>
}

export { Hint, HintProvider }
