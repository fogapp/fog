// fog's toaster: shadcn's sonner Toaster (ui/sonner, upstream) with the two
// things every fog app needs from it. Owned by fog-ui, not upstream.
//
// - No keyboard shortcut. sonner's Alt+T jumps focus into the toasts; on a
//   Mac, Option+T types a character, so while a toast was up it pulled the
//   caret out of whatever text field you were typing in.
// - Usable over a dialog. A modal dialog (Radix) sets pointer-events: none
//   on <body>, so a toast's ✕ or Undo couldn't be clicked; and once they can,
//   Radix counts the press as outside the dialog and closes it. Toasts get
//   pointer-events back, and a press on one stops at <body>, after React (at
//   the app's root) has handled it, so sonner's own buttons and swipe still
//   work, and before Radix's listener on the document sees it.
import { useEffect } from "react"
import { cn } from "cn"
import type { ToasterProps } from "sonner"
import { Toaster as Sonner } from "@/fog-ui/ui/sonner"

function stopAtBody(event: PointerEvent) {
  if (event.target instanceof Element && event.target.closest("[data-sonner-toaster]")) event.stopPropagation()
}

function Toaster({ toastOptions, ...props }: ToasterProps) {
  useEffect(() => {
    document.body.addEventListener("pointerdown", stopAtBody)
    return () => document.body.removeEventListener("pointerdown", stopAtBody)
  }, [])

  return (
    <Sonner
      hotkey={[]}
      {...props}
      toastOptions={{
        ...toastOptions,
        classNames: {
          ...toastOptions?.classNames,
          toast: cn("pointer-events-auto", toastOptions?.classNames?.toast),
        },
      }}
    />
  )
}

export { Toaster }
