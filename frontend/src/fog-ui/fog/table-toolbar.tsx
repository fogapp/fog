// What sits around a fog data table: the toolbar over it (a search, filter
// menus, the count), the chips that say which filters are on, the bar that
// acts on the ticked rows, and the pager or "Show more" under it.
//
// Each is its own piece, fed by fog-table-state's hooks (useTableFilter,
// useRowSelection, usePagination) or by the caller's own state, so a table
// takes only the parts it needs and a server-filtered table can use the same
// ones. None of them listens to the whole window: the search clears on its
// own Escape, and no key reaches past the toolbar.
import * as React from "react"
import { CheckIcon, ChevronLeftIcon, ChevronRightIcon, Columns3Icon, DownloadIcon, ListFilterIcon, LoaderCircleIcon, SearchIcon, XIcon } from "lucide-react"
import { cn } from "cn"
import { NONE, columnLabel, downloadCsv, toCsv, type EngineColumn, type FacetCount, type Filters } from "@/fog-ui/fog/table-engine"
import { Checkbox } from "@/fog-ui/fog/checkbox"
import { Button } from "@/fog-ui/ui/button"
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/fog-ui/ui/command"
import { Input } from "@/fog-ui/ui/input"
import { Popover, PopoverContent, PopoverTrigger } from "@/fog-ui/ui/popover"

/** The strip over a table. Put the search first and the count last; anything goes between. */
export function TableToolbar({ className, ...props }: React.ComponentProps<"div">) {
  return <div data-slot="table-toolbar" className={cn("flex flex-wrap items-center gap-2 px-4 py-2", className)} {...props} />
}

export interface TableSearchProps extends Omit<React.ComponentProps<"input">, "value" | "onChange"> {
  value: string
  onChange: (value: string) => void
}

/** A search field. Escape clears it, and only when there's something to clear, so a dialog around it still closes on a second Escape. */
export function TableSearch({ value, onChange, className, placeholder = "Search…", onKeyDown, ...props }: TableSearchProps) {
  return (
    <div className={cn("relative w-full max-w-64 min-w-40 flex-1", className)}>
      <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        type="search"
        aria-label={props["aria-label"] ?? placeholder.replace(/…$/, "")}
        placeholder={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => {
          onKeyDown?.(event)
          if (event.key === "Escape" && value) {
            event.preventDefault()
            event.stopPropagation()
            onChange("")
          }
        }}
        className="h-8 pl-8 [&::-webkit-search-cancel-button]:hidden"
        {...props}
      />
    </div>
  )
}

export interface TableCountProps extends React.ComponentProps<"p"> {
  shown: number
  total: number
  /** What a row is: "error" → "3 of 12 errors". Plural by adding "s" unless `plural` says otherwise. */
  noun?: string
  plural?: string
  loading?: boolean
}

/** "12 errors", or "3 of 12 errors" while filtered. Read out as it changes. */
export function TableCount({ shown, total, noun, plural, loading, className, ...props }: TableCountProps) {
  const word = noun ? ` ${total === 1 ? noun : (plural ?? `${noun}s`)}` : ""
  const n = (x: number) => x.toLocaleString()
  return (
    <p role="status" className={cn("ml-auto text-xs text-muted-foreground tabular-nums", className)} {...props}>
      {loading ? "Loading…" : shown === total ? `${n(total)}${word}` : `${n(shown)} of ${n(total)}${word}`}
    </p>
  )
}

export interface FacetFilterProps {
  /** The menu's button: the column's name. */
  label: string
  options: readonly FacetCount[]
  /** The values ticked. */
  selected: readonly string[]
  onToggle: (value: string) => void
  onClear?: () => void
  /** How a value reads (a status code → "Open"). NONE reads as "None". */
  formatValue?: (value: string) => React.ReactNode
  /** A search over the values, when there are more than this. Default 8. */
  searchOver?: number
  className?: string
}

/** A column's filter: a button that opens its values, each with how many rows it would show, any number ticked. */
export function FacetFilter({ label, options, selected, onToggle, onClear, formatValue, searchOver = 8, className }: FacetFilterProps) {
  const format = (value: string) => (value === NONE ? "None" : (formatValue?.(value) ?? value))
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="outline" size="sm" className={cn("h-8 gap-1.5 border-dashed", selected.length && "border-solid", className)}>
          <ListFilterIcon aria-hidden />
          {label}
          {selected.length ? (
            <span className="rounded-sm bg-primary/10 px-1.5 text-xs text-foreground tabular-nums">
              {selected.length === 1 ? format(selected[0]!) : selected.length}
            </span>
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-56 p-0">
        <Command>
          {options.length > searchOver ? <CommandInput placeholder={label} /> : null}
          <CommandList>
            <CommandEmpty>No {label.toLowerCase()} matches.</CommandEmpty>
            <CommandGroup>
              {options.map((option) => {
                const on = selected.includes(option.value)
                return (
                  <CommandItem
                    key={option.value}
                    value={option.value === NONE ? "None" : option.value}
                    onSelect={() => onToggle(option.value)}
                    data-checked={on ? "" : undefined}
                  >
                    {on ? <span className="sr-only">Filtering by </span> : null}
                    <span
                      aria-hidden
                      className={cn(
                        "grid size-4 place-items-center rounded-[4px] border border-input",
                        on && "border-primary bg-primary text-primary-foreground",
                      )}
                    >
                      {on ? <CheckIcon className="size-3" /> : null}
                    </span>
                    <span className="min-w-0 flex-1 truncate">{format(option.value)}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">{option.count}</span>
                  </CommandItem>
                )
              })}
            </CommandGroup>
          </CommandList>
          {selected.length && onClear ? (
            <div className="border-t border-border p-1">
              <Button variant="ghost" size="sm" className="w-full justify-center" onClick={onClear}>
                Clear
              </Button>
            </div>
          ) : null}
        </Command>
      </PopoverContent>
    </Popover>
  )
}

export interface FilterChipsProps {
  filters: Filters
  /** A column's name, by key. A column with no label here still shows, by key. */
  labels?: Readonly<Record<string, string>>
  formatValue?: (column: string, value: string) => React.ReactNode
  onRemove: (column: string, value: string) => void
  onClearAll?: () => void
  className?: string
}

/** The filters that are on, each one a chip that takes it off, and "Clear all". Nothing when none are. */
export function FilterChips({ filters, labels, formatValue, onRemove, onClearAll, className }: FilterChipsProps) {
  const chips = Object.entries(filters).flatMap(([column, values]) => values.map((value) => ({ column, value })))
  if (!chips.length) return null
  return (
    <ul aria-label="Filters" className={cn("flex flex-wrap items-center gap-1.5", className)}>
      {chips.map(({ column, value }) => {
        const shown = value === NONE ? "None" : (formatValue?.(column, value) ?? value)
        const name = labels?.[column] ?? column
        return (
          <li key={`${column}\u0000${value}`}>
            <span className="inline-flex h-6 items-center gap-1 rounded-full border border-border pr-1 pl-2.5 text-xs">
              <span className="text-muted-foreground">{name}:</span>
              {shown}
              <button
                type="button"
                aria-label={`Remove filter ${name}: ${typeof shown === "string" ? shown : value}`}
                onClick={() => onRemove(column, value)}
                className="grid size-4 place-items-center rounded-full text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                <XIcon aria-hidden className="size-3" />
              </button>
            </span>
          </li>
        )
      })}
      {onClearAll && chips.length > 1 ? (
        <li>
          <Button variant="ghost" size="xs" onClick={onClearAll}>
            Clear all
          </Button>
        </li>
      ) : null}
    </ul>
  )
}

export interface BulkBarProps extends React.ComponentProps<"div"> {
  count: number
  /** What a row is, for "3 errors selected". */
  noun?: string
  plural?: string
  onClear: () => void
  /** Stick to the top of whatever scrolls, over the table. */
  sticky?: boolean
  /** "Select all N matching" past the rows on show: useAllMatching's state, and how many match. */
  matching?: { total: number; all: boolean; offer: boolean; selectAll: () => void }
}

/** The ticked rows' actions: how many, the actions (children), and a way out. Nothing when nothing is ticked. */
export function BulkBar({ count, noun, plural, onClear, sticky, matching, className, children, ...props }: BulkBarProps) {
  if (count === 0) return null
  const shown = matching?.all ? matching.total : count
  const word = noun ? ` ${shown === 1 ? noun : (plural ?? `${noun}s`)}` : ""
  const many = (n: number) => `${n.toLocaleString()}${noun ? ` ${n === 1 ? noun : (plural ?? `${noun}s`)}` : ""}`
  return (
    <div
      role="region"
      aria-label="Selected rows"
      data-slot="table-bulk-bar"
      className={cn(
        "flex flex-wrap items-center gap-2 border-b border-border bg-primary/5 px-4 py-2 text-sm",
        sticky && "sticky top-[var(--fog-table-top,0px)] z-20",
        className,
      )}
      {...props}
    >
      <span className="font-medium tabular-nums">
        {matching?.all ? `All ${shown.toLocaleString()}${word} selected` : `${shown.toLocaleString()}${word} selected`}
      </span>
      {matching?.offer ? (
        <Button variant="link" size="sm" className="h-auto p-0" onClick={matching.selectAll}>
          Select all {many(matching.total)} that match
        </Button>
      ) : null}
      <div className="flex flex-wrap items-center gap-1.5">{children}</div>
      <Button variant="ghost" size="sm" className="ml-auto" onClick={onClear}>
        Clear selection
      </Button>
    </div>
  )
}

export interface TablePagerProps {
  /** Zero-based. */
  page: number
  pageCount: number
  onPageChange: (page: number) => void
  /** With these, it says "26–50 of 230" (start zero-based, end one past). */
  start?: number
  end?: number
  total?: number
  /** What a row is: "26–50 of 1,204 plays". */
  noun?: string
  plural?: string
  className?: string
}

/** Previous and next, and where you are. Nothing when there's only one page. */
export function TablePager({ page, pageCount, onPageChange, start, end, total, noun, plural, className }: TablePagerProps) {
  if (pageCount <= 1) return null
  const n = (x: number) => x.toLocaleString()
  const word = noun && total !== undefined ? ` ${total === 1 ? noun : (plural ?? `${noun}s`)}` : ""
  const range =
    start !== undefined && end !== undefined && total !== undefined
      ? `${n(start + 1)}–${n(end)} of ${n(total)}${word}`
      : `Page ${n(page + 1)} of ${n(pageCount)}`
  return (
    <nav aria-label="Pages" className={cn("flex items-center justify-end gap-2 px-4 py-2 text-xs text-muted-foreground", className)}>
      <span className="tabular-nums" aria-live="polite">
        {range}
      </span>
      <Button variant="ghost" size="icon-sm" aria-label="Previous page" disabled={page <= 0} onClick={() => onPageChange(page - 1)}>
        <ChevronLeftIcon aria-hidden />
      </Button>
      <Button variant="ghost" size="icon-sm" aria-label="Next page" disabled={page >= pageCount - 1} onClick={() => onPageChange(page + 1)}>
        <ChevronRightIcon aria-hidden />
      </Button>
    </nav>
  )
}

export interface LoadMoreProps {
  onLoadMore: () => void
  /** There is more to load. Without it, nothing is drawn. */
  hasMore: boolean
  loading?: boolean
  /** The button's words. Default "Show more". */
  label?: React.ReactNode
  className?: string
}

/** "Show more", under a list that loads in pages (an infinite query). */
export function LoadMore({ onLoadMore, hasMore, loading, label = "Show more", className }: LoadMoreProps) {
  if (!hasMore) return null
  return (
    <div className={cn("flex justify-center px-4 py-3", className)}>
      <Button variant="outline" size="sm" disabled={loading} onClick={onLoadMore}>
        {loading ? <LoaderCircleIcon aria-hidden className="animate-spin" /> : null}
        {loading ? "Loading…" : label}
      </Button>
    </div>
  )
}

export interface ColumnsMenuProps {
  /** The table's columns, or just their keys and names (`columnLabel` gives a column's). */
  columns: readonly { key: string; label?: string; header?: React.ReactNode; hideable?: boolean }[]
  hidden: readonly string[]
  onHiddenChange: (keys: readonly string[]) => void
  /** Offer "Reset" (useColumnPrefs' reset). */
  onReset?: () => void
  className?: string
}

/** Which columns show: a button that opens a tick per column. At least one stays shown. */
export function ColumnsMenu({ columns, hidden, onHiddenChange, onReset, className }: ColumnsMenuProps) {
  const choosable = columns.filter((c) => c.hideable ?? true)
  const shownCount = columns.filter((c) => !hidden.includes(c.key)).length
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="outline" size="sm" className={cn("h-8 gap-1.5", className)}>
          <Columns3Icon aria-hidden />
          Columns
          {hidden.length ? <span className="text-xs text-muted-foreground tabular-nums">{columns.length - hidden.length}/{columns.length}</span> : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-56 p-1">
        <ul aria-label="Columns" className="max-h-72 overflow-y-auto">
          {choosable.map((column) => {
            const name = columnLabel(column)
            const on = !hidden.includes(column.key)
            return (
              <li key={column.key}>
                <label className="flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 text-sm hover:bg-accent">
                  <Checkbox
                    checked={on}
                    // The last column shown can't go.
                    disabled={on && shownCount <= 1}
                    onCheckedChange={(next) => onHiddenChange(next ? hidden.filter((k) => k !== column.key) : [...hidden, column.key])}
                  />
                  <span className="min-w-0 flex-1 truncate">{name}</span>
                </label>
              </li>
            )
          })}
        </ul>
        {onReset && hidden.length ? (
          <div className="border-t border-border p-1">
            <Button variant="ghost" size="sm" className="w-full justify-center" onClick={onReset}>
              Reset
            </Button>
          </div>
        ) : null}
      </PopoverContent>
    </Popover>
  )
}

export interface ExportButtonProps<Row> {
  /** The table's columns: those with an exportValue or sortValue go in (see toCsv). */
  columns: readonly (EngineColumn<Row> & { label?: string; header?: unknown; srHeader?: string })[]
  /** The rows to export, in the order wanted: what's shown, or everything that matches. */
  rows: readonly Row[] | (() => readonly Row[] | Promise<readonly Row[]>)
  filename: string
  label?: React.ReactNode
  className?: string
}

/** "Export": the rows as a CSV file, from the table's own columns. */
export function ExportButton<Row>({ columns, rows, filename, label = "Export", className }: ExportButtonProps<Row>) {
  const [busy, setBusy] = React.useState(false)
  return (
    <Button
      variant="outline"
      size="sm"
      className={cn("h-8 gap-1.5", className)}
      disabled={busy}
      onClick={async () => {
        setBusy(true)
        try {
          const list = typeof rows === "function" ? await rows() : rows
          downloadCsv(filename, toCsv(columns, list))
        } finally {
          setBusy(false)
        }
      }}
    >
      {busy ? <LoaderCircleIcon aria-hidden className="animate-spin" /> : <DownloadIcon aria-hidden />}
      {label}
    </Button>
  )
}
