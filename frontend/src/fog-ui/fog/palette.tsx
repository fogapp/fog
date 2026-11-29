// fog's command palette: ⌘K, a search field over a list of places and
// verbs, on shadcn's command (cmdk) list in a dialog. Owned by fog-ui, not
// upstream. Each app keeps its own commands and its own search; this is the
// shell around them, the same in every app:
//
// - a panel near the top of the window, over everything (the apps' own
//   dialogs and players sit at z-60/70, so the palette sits above them);
// - the field takes focus on open; arrows walk the rows, Enter runs one,
//   Escape closes, and focus goes back where it was;
// - cmdk narrows and ranks the rows, or, with filter={false}, the app does
//   (its own scoring, a server search) and the rows show in its order;
// - a row is an icon, a label, a quieter hint and a shortcut;
// - a toolbar between the field and the list (what the search covers), the
//   field's icon, the highlighted row (value), and Escape (step back first)
//   are the app's to set.
//
// usePaletteHotkey (./palette-hotkey) binds ⌘K / Ctrl+K, anywhere.
import * as React from "react"
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react"
import { Command as CommandPrimitive } from "cmdk"
import { SearchIcon } from "lucide-react"
import { Dialog as DialogPrimitive } from "radix-ui"
import { cn } from "cn"
import { Command, CommandEmpty, CommandGroup, CommandItem, CommandList, CommandSeparator, CommandShortcut } from "@/fog-ui/ui/command"
import { DialogOverlay, DialogPortal } from "@/fog-ui/ui/dialog"

function Palette({
  open,
  onOpenChange,
  title = "Command palette",
  description,
  placeholder = "Type a command or search…",
  search,
  onSearchChange,
  filter = true,
  loading,
  loadingText = "Looking…",
  empty = "Nothing matches.",
  footer,
  toolbar,
  icon,
  value,
  onValueChange,
  onKeyDown,
  onEscapeKeyDown,
  className,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Named for screen readers; not shown. */
  title?: string
  description?: string
  placeholder?: string
  /** The field's text, held by the caller (to search a server, or score rows itself). */
  search?: string
  onSearchChange?: (search: string) => void
  /** false: the caller narrows and orders the rows; cmdk shows them as given. */
  filter?: boolean
  loading?: boolean
  loadingText?: ReactNode
  /** Said when nothing matches what was typed. */
  empty?: ReactNode
  /** Under the list: the keys, a note on what happened. */
  footer?: ReactNode
  /** Between the field and the list: what the search covers (scope chips, a kind). */
  toolbar?: ReactNode
  /** In place of the field's search icon (a mode's own icon). */
  icon?: ReactNode
  /**
   * The highlighted row's value, to read it (a second action on ⇧↵) or set
   * it. Left alone, the palette keeps one highlighted itself.
   */
  value?: string
  onValueChange?: (value: string) => void
  /** Before cmdk's own keys; prevent the event to keep a key from it (⇧↵ for something else). */
  onKeyDown?: (event: React.KeyboardEvent<HTMLDivElement>) => void
  /** Before Escape closes the palette; prevent it to step back instead (leave a mode, close a panel). */
  onEscapeKeyDown?: (event: KeyboardEvent) => void
  className?: string
  children: ReactNode
}) {
  // Radix gives focus back only to a DialogTrigger, and the palette has none
  // (⌘K, a header box), so it remembers what had focus as it opened. The
  // panel mounts a render later, so this still sees the page's focus.
  const opener = useRef<HTMLElement | null>(null)
  useLayoutEffect(() => {
    if (open) opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
  }, [open])

  // The highlighted row is held here. cmdk re-highlights only when its own
  // search changes, so when the rows are replaced under the same text (a
  // server answering, the page's results arriving) nothing was highlighted
  // and Enter did nothing. After every render the highlight is put right: on
  // the first row, or, once the person has moved it, wherever they put it
  // while that row is still there.
  const listId = useId()
  // Until the person moves the highlight (arrows, the pointer), it follows
  // the first row, so rows arriving above it (a server answering above a
  // "search elsewhere" row) take it. Typing, or opening again, lets go.
  const moved = useRef(false)
  const [own, setOwn] = useState("")
  const highlighted = value ?? own
  const setHighlighted = (next: string) => {
    setOwn(next)
    onValueChange?.(next)
  }
  useLayoutEffect(() => {
    if (!open) {
      moved.current = false
      return
    }
    const rows = [...(document.getElementById(listId)?.querySelectorAll<HTMLElement>("[cmdk-item]") ?? [])].filter(
      (row) => row.getAttribute("aria-disabled") !== "true",
    )
    if (moved.current && rows.some((row) => row.getAttribute("data-value") === highlighted)) return
    const first = rows[0]?.getAttribute("data-value") ?? ""
    if (first === highlighted) return
    // The rows exist only in the DOM (they're the caller's children), so the
    // highlight can only be put right after they render.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setOwn(first)
    onValueChange?.(first)
  }, [open, listId, highlighted, children, onValueChange])
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPortal>
        <DialogOverlay className="z-[90]" />
        <DialogPrimitive.Content
          data-slot="palette"
          onEscapeKeyDown={onEscapeKeyDown}
          onCloseAutoFocus={(e) => {
            e.preventDefault()
            // Unless running a row moved focus somewhere on purpose.
            if (!document.activeElement || document.activeElement === document.body) opener.current?.focus({ preventScroll: true })
          }}
          // No description: say so, or Radix warns that one is missing.
          {...(description ? {} : { "aria-describedby": undefined })}
          className={cn(
            "fixed top-[12vh] left-1/2 z-[90] w-[calc(100%-2rem)] max-w-xl -translate-x-1/2 overflow-hidden rounded-xl border bg-popover text-popover-foreground shadow-2xl outline-none",
            "data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95",
            className,
          )}
        >
          <DialogPrimitive.Title className="sr-only">{title}</DialogPrimitive.Title>
          {description ? (
            <DialogPrimitive.Description className="sr-only">{description}</DialogPrimitive.Description>
          ) : null}
          <Command
            id={listId}
            shouldFilter={filter}
            loop
            label={title}
            value={highlighted}
            onValueChange={setHighlighted}
            onKeyDown={(e) => {
              onKeyDown?.(e)
              if (["ArrowDown", "ArrowUp", "Home", "End", "PageDown", "PageUp"].includes(e.key)) moved.current = true
            }}
            onPointerMove={(e) => {
              if (e.target instanceof Element && e.target.closest("[cmdk-item]")) moved.current = true
            }}
            className="rounded-none bg-transparent"
          >
            {/* shadcn's CommandInput, with its icon replaceable; the data-slots are the same. */}
            <div data-slot="command-input-wrapper" className="flex h-11 items-center gap-2 border-b px-3">
              {icon ?? <SearchIcon className="size-4 shrink-0 opacity-50" />}
              <CommandPrimitive.Input
                data-slot="command-input"
                placeholder={placeholder}
                value={search}
                onValueChange={(text) => {
                  moved.current = false
                  onSearchChange?.(text)
                }}
                className="flex h-11 w-full rounded-md bg-transparent py-3 text-sm outline-hidden placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50"
              />
            </div>
            {toolbar ? (
              <div data-slot="palette-toolbar" className="flex flex-wrap items-center gap-1.5 border-b border-border px-3 py-2">
                {toolbar}
              </div>
            ) : null}
            <CommandList className="max-h-[50vh]">
              {loading ? (
                <div role="status" className="px-4 py-3 text-sm text-muted-foreground">
                  {loadingText}
                </div>
              ) : (
                <CommandEmpty>{empty}</CommandEmpty>
              )}
              {children}
            </CommandList>
            {footer ? <div data-slot="palette-footer" className="flex items-center justify-between gap-3 border-t border-border px-3 py-1.5 text-[11px] text-muted-foreground">{footer}</div> : null}
          </Command>
        </DialogPrimitive.Content>
      </DialogPortal>
    </DialogPrimitive.Root>
  )
}

/** A heading over a run of rows. */
function PaletteGroup(props: React.ComponentProps<typeof CommandGroup>) {
  return <CommandGroup {...props} />
}

function PaletteSeparator(props: React.ComponentProps<typeof CommandSeparator>) {
  return <CommandSeparator {...props} />
}

/**
 * One row. `value` identifies it (and, with filtering on, is what cmdk
 * matches, with `keywords`); give it the row's label plus anything else it
 * should be found by. onSelect runs on Enter or a click.
 */
function PaletteItem({
  value,
  keywords,
  onSelect,
  disabled,
  icon,
  hint,
  shortcut,
  className,
  children,
  ...props
}: Omit<React.ComponentProps<typeof CommandItem>, "value" | "onSelect" | "children"> & {
  value: string
  keywords?: string[]
  onSelect: () => void
  disabled?: boolean
  /** Before the label: an icon, a status dot. */
  icon?: ReactNode
  /** After the label, quieter: where it is, what kind. */
  hint?: ReactNode
  /** At the end: its keys (⌘S, g h). */
  shortcut?: ReactNode
  className?: string
  children: ReactNode
}) {
  // Anything else (aria-expanded on a row that opens a panel, data-*) goes on the row.
  return (
    <CommandItem {...props} value={value} keywords={keywords} onSelect={onSelect} disabled={disabled} className={cn("gap-2 px-3 py-1.5", className)}>
      {icon}
      <span className="min-w-0 truncate">{children}</span>
      {hint ? <span className="ml-auto min-w-0 truncate pl-2 text-xs text-muted-foreground">{hint}</span> : null}
      {shortcut ? <CommandShortcut className={hint ? "ml-2" : undefined}>{shortcut}</CommandShortcut> : null}
    </CommandItem>
  )
}

export { Palette, PaletteGroup, PaletteItem, PaletteSeparator }
