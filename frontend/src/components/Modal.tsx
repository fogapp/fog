// Modal: the page dims and one panel takes over. It closes the three ways an
// operator will try — the ✕, the backdrop, Escape — because a dialog that
// only closes one way reads as a dialog that's stuck.
//
// fog-ui's dialog (Radix) does the work: Tab stays inside the panel, focus
// goes back to whatever opened it, the page behind can't scroll, and a
// dialog opened from a dialog (a folder picker) takes Escape first.
//
// A dialog is one of the few solid surfaces (fog-900): a veil over a dimmed
// page would let the page bleed through.

import { useState, type ReactNode } from "react";
import { Dialog, DialogClose, DialogContent, DialogTitle } from "@/fog-ui/ui/dialog";

// Above a phone's width the panel takes its caller's width; below it, the
// screen less a margin. Spelled out so Tailwind sees each class.
const WIDTHS = {
  "max-w-xs": "sm:max-w-xs",
  "max-w-sm": "sm:max-w-sm",
  "max-w-md": "sm:max-w-md",
  "max-w-lg": "sm:max-w-lg",
  "max-w-xl": "sm:max-w-xl",
  "max-w-2xl": "sm:max-w-2xl",
} as const;

export default function Modal({
  title,
  onClose,
  width = "max-w-lg",
  flush = false,
  children,
}: {
  title: string;
  onClose: () => void;
  width?: keyof typeof WIDTHS;
  // The body lays out its own edge-to-edge sections (a picker's breadcrumb,
  // list and footer) instead of sitting in the padded scroll area.
  flush?: boolean;
  children: ReactNode;
}) {
  const opener = useOpener();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        showCloseButton={false}
        aria-describedby={undefined}
        // Escape is the dialog's: it closes, and the event stays marked
        // handled so a page-level Escape (clear a selection, say) does not
        // fire on the same keystroke the moment the dialog is gone.
        onEscapeKeyDown={(e) => {
          e.preventDefault();
          onClose();
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          opener?.focus();
        }}
        className={`flex max-h-[80vh] flex-col gap-0 rounded-xl border-veil-edge bg-fog-900 p-0 text-ink shadow-2xl shadow-black/50 ${WIDTHS[width]}`}
      >
        <div className="flex items-center border-b border-hair px-4 py-3 pr-10">
          <DialogTitle className="text-sm leading-normal font-medium text-ink">{title}</DialogTitle>
        </div>
        {flush ? children : <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4">{children}</div>}
        {/* Last in the panel so opening it focuses the first field, not the ✕;
            drawn in the header's corner. */}
        <DialogClose className="absolute top-2.5 right-3 rounded px-1 text-ink-muted hover:text-ink" title="Close" aria-label="Close">
          ✕
        </DialogClose>
      </DialogContent>
    </Dialog>
  );
}

// Whatever had focus as the dialog opened: the button that opened it, as a
// rule. Radix hands focus back only to its own DialogTrigger, and fog's
// dialogs are opened by plain buttons, so the dialog remembers it itself.
// A menu item is gone by the time the dialog closes, so for one of those
// it is the button that opened the menu.
function useOpener() {
  const [opener] = useState(() => {
    const el = document.activeElement;
    if (!(el instanceof HTMLElement)) return null;
    const menu = el.closest<HTMLElement>("[role=menu][id]");
    const trigger = menu && document.querySelector<HTMLElement>(`[aria-controls="${CSS.escape(menu.id)}"]`);
    return trigger ?? el;
  });
  return opener;
}
