// The strip on top of every fog data table, and the frame it sits in. Lifted
// from fin's filter bar, so a table reads and works the same in every app:
//
//   [Merchant is Acme ×] [Amount > 50 ×] (+) match ALL   🔍 search…  1,204 results  Clear filters      …actions  ⚙ Display  ⧩ Filter
//
// - Filters are conditions (fog-table-engine): a field, an operator and a
//   value, any number, all or any of which must hold. The funnel (or the +
//   after the pills) opens a list of fields; pointing at one opens its value
//   picker beside it, so nothing reaches the table until a value is chosen.
//   A pill opens its own editor; its × removes it.
// - A field's kind (text, number, date, choice) picks its operators and its
//   editor. A field can bring its own editor and display instead (fin's
//   merchant and account pickers), for values that need looking up.
// - Search is a magnifier that opens into a field; Escape clears and closes it.
// - Display: grouping, a first and second sort, which columns show, and
//   whatever toggles the page adds.
// - `actions` is the page's own: saved views, export, refresh, a selection
//   toggle. Small ghost icon buttons, as TableIconButton draws them.
//
// TableFrame is the card the table sits in: the strip and a bulk bar stick to
// the top of whatever scrolls, and the table's sticky header sits under them
// (it sets --fog-table-top from the strip's own height).
import * as React from "react"
import { useLayoutEffect, useRef, useState, type ReactNode } from "react"
import { createPortal } from "react-dom"
import { ArrowDownIcon, ArrowUpIcon, ChevronLeftIcon, ChevronRightIcon, FilterIcon, SearchIcon, SlidersHorizontalIcon, XIcon } from "lucide-react"
import { cn } from "cn"
import {
  OPERATOR_LABELS,
  OPERATORS,
  columnLabel,
  needsValue,
  newCondition,
  type Condition,
  type ConditionField,
  type ConditionOperator,
  type SortDirection,
  type SortState,
} from "@/fog-ui/fog/table-engine"
import { Hint } from "@/fog-ui/fog/hint"
import { Button } from "@/fog-ui/ui/button"
import { Input } from "@/fog-ui/ui/input"
import { Popover, PopoverAnchor, PopoverContent, PopoverTrigger } from "@/fog-ui/ui/popover"

// ── Fields ───────────────────────────────────────────────────────────────

/** What a custom editor is given: the condition so far, and how to finish it. */
export interface FieldEditorProps {
  operator: ConditionOperator
  value: string
  /** Change the value (and the operator) without closing. */
  onChange: (value: string, operator?: ConditionOperator) => void
  /** Choose this value (and operator) and close. */
  onCommit: (value: string, operator?: ConditionOperator) => void
}

/** A field the filter bar offers: the engine's field, plus how it looks here. */
export interface FilterField<Row = unknown> extends ConditionField<Row> {
  /** An editor of the page's own, for a value that needs looking up (a merchant, an account). */
  editor?: (props: FieldEditorProps) => ReactNode
  /** How a chosen value reads in its pill. Default: the option's label, a formatted date, or the value. */
  display?: (value: string, operator: ConditionOperator) => ReactNode
  /** The value as words, for the pill's name to a screen reader when `display` draws something richer. */
  displayText?: (value: string, operator: ConditionOperator) => string
  /**
   * The choice for "has no value" (blank), and "is empty" / "is set" for
   * other kinds. Its label, or false for a field that's never empty (a
   * type, a source). Default "None".
   */
  blank?: string | false
  /** Offered in the filter picker. False for a field old filters still use (a saved view's) that new ones shouldn't. Default true. */
  pickable?: boolean
}

/** Any table's field, as the bar's own parts handle it (they never read a row). */
type AnyField = FilterField<never>

// ── Look ─────────────────────────────────────────────────────────────────

const ICON_BUTTON =
  "inline-grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground outline-none transition-colors hover:bg-(--fog-table-hover) hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:pointer-events-none disabled:opacity-50 [&_svg]:size-3.5"
const ICON_BUTTON_ON = "text-primary hover:bg-primary/10 hover:text-primary"
const PANEL = "w-auto min-w-44 overflow-hidden p-0"
const ROW_BUTTON =
  "flex w-full items-center px-3 py-2 text-left text-sm outline-none transition-colors hover:bg-(--fog-table-hover) focus-visible:bg-(--fog-table-hover)"
const SECTION = "mb-2 text-xs font-semibold tracking-wide text-muted-foreground uppercase"

export interface TableIconButtonProps extends React.ComponentProps<"button"> {
  /** What it does: its name for a screen reader and its hint. */
  label: string
  /** It stands for something switched on (filters set, a view chosen): drawn in the brand colour. */
  on?: boolean
}

/** A small ghost icon button for the strip's actions: export, refresh, a selection toggle. */
export function TableIconButton({ label, on, className, children, ...props }: TableIconButtonProps) {
  return (
    <Hint text={label}>
      <button type="button" aria-label={label} className={cn(ICON_BUTTON, on && ICON_BUTTON_ON, className)} {...props}>
        {children}
      </button>
    </Hint>
  )
}

/** A two-to-four way switch: an operator, a grouping. */
function Segmented<T extends string>({ value, options, onChange, label }: { value: T; options: readonly { value: T; label: string }[]; onChange: (v: T) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex flex-wrap rounded-md border border-border p-0.5">
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={value === option.value}
          onClick={() => onChange(option.value)}
          className={cn(
            "rounded-[5px] px-2 py-0.5 text-xs outline-none transition-colors focus-visible:ring-[3px] focus-visible:ring-ring/50",
            value === option.value ? "bg-(--fog-table-band) font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
          )}
        >
          {option.label}
        </button>
      ))}
    </div>
  )
}

const SELECT =
  "h-7 rounded-md border border-input bg-transparent pr-6 pl-1.5 text-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

// ── Values ───────────────────────────────────────────────────────────────

function monthLabel(value: string): string {
  const [y, m] = value.split("-").map(Number)
  if (!y || !m) return value
  return new Date(y, m - 1, 1).toLocaleDateString(undefined, { month: "short", year: "numeric" })
}

function dayLabel(value: string): string {
  const day = new Date(`${value}T12:00:00`)
  return Number.isNaN(day.getTime()) ? value : day.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" })
}

function shownValue(field: AnyField | undefined, condition: Condition): ReactNode {
  if (!needsValue(condition.operator)) return null
  if (field?.display) return field.display(condition.value, condition.operator)
  if (field?.kind === "choice") return field.options?.find((o) => o.value === condition.value)?.label ?? condition.value
  if (field?.kind === "date") return condition.operator === "month" ? monthLabel(condition.value) : dayLabel(condition.value)
  return condition.value
}

const OPERATOR_SWITCH: Partial<Record<string, { value: ConditionOperator; label: string }[]>> = {
  number: [
    { value: "greater_than", label: ">" },
    { value: "equals", label: "=" },
    { value: "less_than", label: "<" },
  ],
  date: [
    { value: "month", label: "Month" },
    { value: "gte", label: "After" },
    { value: "lte", label: "Before" },
  ],
  text: [
    { value: "contains", label: "Contains" },
    { value: "equals", label: "Is" },
    { value: "not_equals", label: "Isn't" },
  ],
}

/**
 * A field's value picker: the field's own editor, a list of choices, or an
 * operator switch over a box. `commit` finishes the condition.
 */
function ValueEditor({
  field,
  operator,
  value,
  onChange,
  onCommit,
}: {
  field: AnyField
  operator: ConditionOperator
  value: string
  onChange: (value: string, operator?: ConditionOperator) => void
  onCommit: (value: string, operator?: ConditionOperator) => void
}) {
  if (field.editor) return <div className="min-w-56 p-2">{field.editor({ operator, value, onChange, onCommit })}</div>

  if (field.kind === "choice") {
    return (
      <ul className="max-h-72 min-w-44 overflow-y-auto py-1">
        {(field.options ?? []).map((option) => (
          <li key={option.value}>
            <button
              type="button"
              onClick={() => onCommit(option.value, operator === "not_equals" ? "not_equals" : "equals")}
              className={cn(ROW_BUTTON, value === option.value && "font-medium text-primary")}
            >
              {option.label}
            </button>
          </li>
        ))}
        {field.blank !== false ? (
          <li className="border-t border-border">
            <button type="button" onClick={() => onCommit("", "blank")} className={cn(ROW_BUTTON, "text-muted-foreground")}>
              {field.blank ?? "None"}
            </button>
          </li>
        ) : null}
      </ul>
    )
  }

  const kind = field.kind
  const switchOptions = OPERATOR_SWITCH[kind]!
  const inputType = kind === "number" ? "number" : kind === "date" ? (operator === "month" ? "month" : "date") : "text"
  const ready = value.trim() !== ""
  return (
    <div className="min-w-52 space-y-2 p-3">
      <Segmented label={`${field.label}: how`} value={switchOptions.some((o) => o.value === operator) ? operator : switchOptions[0]!.value} options={switchOptions} onChange={(next) => onChange(kind === "date" ? "" : value, next)} />
      <Input
        key={inputType}
        autoFocus
        type={inputType}
        value={value}
        placeholder={kind === "text" ? (field.placeholder ?? "Enter text…") : kind === "number" ? "Amount…" : undefined}
        aria-label={field.label}
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter" && ready) onCommit(value)
        }}
        className={cn("h-8 px-2", kind === "number" && "tabular-nums")}
      />
      <Button size="sm" className="w-full" disabled={!ready} onClick={() => onCommit(value)}>
        Apply
      </Button>
      {field.blank !== false ? (
        <div className="flex gap-1 border-t border-border pt-2">
          <Button variant="ghost" size="xs" className="flex-1" aria-pressed={operator === "blank"} onClick={() => onCommit("", "blank")}>
            {OPERATOR_LABELS.blank}
          </Button>
          <Button variant="ghost" size="xs" className="flex-1" aria-pressed={operator === "present"} onClick={() => onCommit("", "present")}>
            {OPERATOR_LABELS.present}
          </Button>
        </div>
      ) : null}
    </div>
  )
}

/** A new condition's picker: the fields, then (beside the one pointed at) its value. */
function FieldPicker({ fields, onAdd }: { fields: readonly AnyField[]; onAdd: (condition: Condition) => void }) {
  const list = useRef<HTMLDivElement>(null)
  const [field, setField] = useState<AnyField | null>(null)
  const [draft, setDraft] = useState<{ operator: ConditionOperator; value: string }>({ operator: "equals", value: "" })
  const [place, setPlace] = useState<{ top: number; left: number; side: "right" | "left" } | null>(null)
  const WIDTH = 232

  // Measured on pointing, not on mount: the popover is still being placed
  // when this mounts. The value picker is portalled and fixed beside the
  // list, because the popover clips what overflows it.
  const point = (next: AnyField, target: HTMLElement) => {
    if (field?.key !== next.key) {
      setField(next)
      setDraft({ operator: next.defaultOperator ?? OPERATORS[next.kind][0]!, value: "" })
    }
    const box = list.current?.getBoundingClientRect()
    if (!box) return
    const side = window.innerWidth - box.right >= WIDTH ? "right" : "left"
    setPlace({ top: target.getBoundingClientRect().top, left: side === "right" ? box.right - 3 : box.left - WIDTH + 3, side })
  }

  const finish = (value: string, operator?: ConditionOperator) => {
    if (!field) return
    const op = operator ?? draft.operator
    if (needsValue(op) && value === "") return
    onAdd(newCondition(field, op, needsValue(op) ? value : ""))
  }

  return (
    <>
      <div ref={list} role="menu" aria-label="Filter by" className="min-w-40 py-1">
        {fields.filter((each) => each.pickable !== false).map((each) => (
          <button
            key={each.key}
            type="button"
            role="menuitem"
            aria-haspopup="dialog"
            aria-expanded={field?.key === each.key}
            onMouseEnter={(event) => point(each, event.currentTarget)}
            onFocus={(event) => point(each, event.currentTarget)}
            onClick={(event) => point(each, event.currentTarget)}
            className={cn(ROW_BUTTON, field?.key === each.key && "bg-(--fog-table-hover)")}
          >
            {place?.side === "left" ? <ChevronLeftIcon aria-hidden className={cn("mr-1.5 size-3.5 shrink-0 text-muted-foreground", field?.key !== each.key && "opacity-0")} /> : null}
            <span className="flex-1">{each.label}</span>
            {place?.side !== "left" ? <ChevronRightIcon aria-hidden className={cn("ml-1.5 size-3.5 shrink-0 text-muted-foreground", field?.key !== each.key && "opacity-0")} /> : null}
          </button>
        ))}
      </div>
      {field && place
        ? createPortal(
            // Still a React child of the popover, so Radix counts clicks and focus here as inside it.
            <div role="dialog" aria-label={field.label} style={{ position: "fixed", top: place.top, left: place.left, width: WIDTH, zIndex: 60 }} className="overflow-hidden rounded-lg border border-border bg-popover text-popover-foreground shadow-xl">
              <ValueEditor
                key={field.key}
                field={field}
                operator={draft.operator}
                value={draft.value}
                onChange={(value, operator) => setDraft((d) => ({ operator: operator ?? d.operator, value }))}
                onCommit={finish}
              />
            </div>,
            document.body,
          )
        : null}
    </>
  )
}

/** One condition as a pill: the field, the operator and the value open its editor; × removes it. */
function Pill({ condition, field, onChange, onRemove }: { condition: Condition; field: AnyField | undefined; onChange: (next: Condition) => void; onRemove: () => void }) {
  const [open, setOpen] = useState(false)
  const value = shownValue(field, condition)
  const name = field?.label ?? condition.field
  const words = !needsValue(condition.operator)
    ? ""
    : (field?.displayText?.(condition.value, condition.operator) ?? (typeof value === "string" || typeof value === "number" ? String(value) : condition.value))
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverAnchor asChild>
        <div data-slot="filter-pill" className="flex items-stretch overflow-hidden rounded-lg border border-border bg-(--fog-table-band) text-xs">
          <PopoverTrigger asChild>
            <button type="button" aria-label={`Filter: ${name} ${OPERATOR_LABELS[condition.operator]}${words ? ` ${words}` : ""}`} className="flex items-center gap-1.5 px-2 py-0.5 outline-none transition-colors hover:bg-(--fog-table-hover) focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset">
              <span className="font-medium">{name}</span>
              <span className="text-muted-foreground">{OPERATOR_LABELS[condition.operator]}</span>
              {value !== null && value !== "" ? <span className="rounded bg-background/60 px-1.5 py-0.5 font-medium">{value}</span> : null}
            </button>
          </PopoverTrigger>
          <Hint text="Remove filter">
            <button type="button" aria-label={`Remove filter ${name}`} onClick={onRemove} className="border-l border-border px-1.5 text-muted-foreground outline-none transition-colors hover:bg-(--fog-table-hover) hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset">
              <XIcon aria-hidden className="size-3" />
            </button>
          </Hint>
        </div>
      </PopoverAnchor>
      <PopoverContent align="start" className={PANEL}>
        {field ? (
          <ValueEditor
            field={field}
            operator={condition.operator}
            value={condition.value}
            onChange={(value, operator) => onChange({ ...condition, value, operator: operator ?? condition.operator })}
            onCommit={(value, operator) => {
              onChange({ ...condition, value: operator && !needsValue(operator) ? "" : value, operator: operator ?? condition.operator })
              setOpen(false)
            }}
          />
        ) : (
          <p className="p-3 text-sm text-muted-foreground">This table no longer filters by {condition.field}.</p>
        )}
      </PopoverContent>
    </Popover>
  )
}

// ── Display ──────────────────────────────────────────────────────────────

export interface TableDisplay {
  /** Grouping: the choices ("none" among them) and the one chosen. */
  groupBy?: { value: string; options: readonly { value: string; label: string }[]; onChange: (value: string) => void }
  /** Sorting: the fields, the first sort, and optionally a second one. */
  sort?: {
    fields: readonly { key: string; label: string }[]
    primary: SortState
    onPrimary: (sort: SortState) => void
    secondary?: SortState | null
    onSecondary?: (sort: SortState | null) => void
  }
  /** Columns: the table's columns, and which are hidden (DataTable's hiddenColumns). */
  columns?: { all: readonly { key: string; label?: string; header?: unknown; srHeader?: string; hideable?: boolean }[]; hidden: readonly string[]; onHiddenChange: (keys: readonly string[]) => void }
  /** Anything else the page shows or hides (fin's "Show transfers"). */
  extras?: ReactNode
}

function SortRow({ label, value, fields, onChange, clearable }: { label: string; value: SortState | null; fields: readonly { key: string; label: string }[]; onChange: (sort: SortState | null) => void; clearable?: boolean }) {
  const flip = (direction: SortDirection): SortDirection => (direction === "asc" ? "desc" : "asc")
  return (
    <div className="flex items-center justify-between gap-2">
      <span className="shrink-0 text-xs text-muted-foreground">{label}</span>
      <div className="flex items-center gap-1">
        <select aria-label={`${label} sort`} value={value?.key ?? ""} onChange={(event) => onChange(event.target.value ? { key: event.target.value, direction: value?.direction ?? "asc" } : null)} className={SELECT}>
          {clearable ? <option value="">None</option> : null}
          {fields.map((field) => (
            <option key={field.key} value={field.key}>
              {field.label}
            </option>
          ))}
        </select>
        {value ? (
          <TableIconButton label={value.direction === "asc" ? "Ascending" : "Descending"} onClick={() => onChange({ ...value, direction: flip(value.direction) })} className="size-7 border border-border">
            {value.direction === "asc" ? <ArrowUpIcon aria-hidden /> : <ArrowDownIcon aria-hidden />}
          </TableIconButton>
        ) : null}
        {clearable && value ? (
          <TableIconButton label="No second sort" onClick={() => onChange(null)} className="size-7 border border-border">
            <XIcon aria-hidden />
          </TableIconButton>
        ) : null}
      </div>
    </div>
  )
}

/** The Display popover's contents, on its own: a settings page's table defaults draw it inline. */
export function TableDisplayPanel({ display, className }: { display: TableDisplay; className?: string }) {
  const { groupBy, sort, columns, extras } = display
  return (
    <div className={cn("w-72 space-y-4 p-4", className)}>
      {groupBy ? (
        <div>
          <p className={SECTION}>Group by</p>
          <Segmented label="Group by" value={groupBy.value} options={groupBy.options} onChange={groupBy.onChange} />
        </div>
      ) : null}
      {sort ? (
        <div className="space-y-2">
          <p className={SECTION}>Sort</p>
          <SortRow label="First" value={sort.primary} fields={sort.fields} onChange={(next) => next && sort.onPrimary(next)} />
          {sort.onSecondary ? <SortRow label="Then" value={sort.secondary ?? null} fields={sort.fields} onChange={sort.onSecondary} clearable /> : null}
        </div>
      ) : null}
      {columns ? (
        <div>
          <p className={SECTION}>Columns</p>
          <div className="flex flex-wrap gap-1.5">
            {columns.all
              .filter((column) => column.hideable ?? true)
              .map((column) => {
                const shown = !columns.hidden.includes(column.key)
                const last = shown && columns.all.filter((c) => !columns.hidden.includes(c.key)).length <= 1
                return (
                  <button
                    key={column.key}
                    type="button"
                    aria-pressed={shown}
                    disabled={last}
                    onClick={() => columns.onHiddenChange(shown ? [...columns.hidden, column.key] : columns.hidden.filter((k) => k !== column.key))}
                    className={cn(
                      "rounded-full border px-3 py-1 text-xs outline-none transition-colors focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:opacity-60",
                      shown ? "border-foreground/30 font-medium text-foreground" : "border-border text-muted-foreground hover:bg-(--fog-table-hover)",
                    )}
                  >
                    {columnLabel(column)}
                  </button>
                )
              })}
          </div>
        </div>
      ) : null}
      {extras}
    </div>
  )
}

/** Whether the display differs from a plain table (drawn in the brand colour when so). */
function displayChanged(display: TableDisplay): boolean {
  return Boolean((display.groupBy && display.groupBy.value !== "none" && display.groupBy.value !== "") || (display.columns && display.columns.hidden.length > 0))
}

// ── The strip ────────────────────────────────────────────────────────────

export interface TableFilterBarProps<Row = never> {
  /** The fields filters can be made on. Without any, the bar has no filters. */
  fields?: readonly FilterField<Row>[]
  conditions?: readonly Condition[]
  onConditionsChange?: (conditions: Condition[]) => void
  /** All conditions must hold (true), or any one. Shown once there are two. */
  matchAll?: boolean
  onMatchAllChange?: (matchAll: boolean) => void
  /** A search over the rows. */
  search?: { value: string; onChange: (value: string) => void; placeholder?: string }
  /** How many rows the filters and search leave ("1,204 results"); nothing while loading. */
  count?: number
  /** What a row is, for the count: "transaction" → "1,204 transactions". Default "result". */
  noun?: string
  plural?: string
  loading?: boolean
  /** Grouping, sorting, columns, extras: the Display popover. */
  display?: TableDisplay
  /** The page's own buttons, before Display and Filter: saved views, export, refresh. */
  actions?: ReactNode
  className?: string
}

export function TableFilterBar<Row = never>({
  fields = [],
  conditions = [],
  onConditionsChange,
  matchAll = true,
  onMatchAllChange,
  search,
  count,
  noun = "result",
  plural,
  loading,
  display,
  actions,
  className,
}: TableFilterBarProps<Row>) {
  const [adding, setAdding] = useState<"funnel" | "plus" | null>(null)
  const [searchOpen, setSearchOpen] = useState(Boolean(search?.value))
  const searchBox = useRef<HTMLInputElement>(null)
  const list: readonly AnyField[] = fields
  const filtering = conditions.length > 0
  const canFilter = list.length > 0 && Boolean(onConditionsChange)

  const add = (condition: Condition) => {
    onConditionsChange?.([...conditions, condition])
    setAdding(null)
  }
  const words = (n: number) => `${n.toLocaleString()} ${n === 1 ? noun : (plural ?? `${noun}s`)}`

  return (
    <div data-slot="table-filter-bar" className={cn("flex flex-wrap items-center gap-2 px-3 py-1.5", className)}>
      {conditions.map((condition) => (
        <Pill
          key={condition.id}
          condition={condition}
          field={list.find((f) => f.key === condition.field)}
          onChange={(next) => onConditionsChange?.(conditions.map((c) => (c.id === condition.id ? next : c)))}
          onRemove={() => onConditionsChange?.(conditions.filter((c) => c.id !== condition.id))}
        />
      ))}

      {filtering && canFilter ? (
        <Popover open={adding === "plus"} onOpenChange={(open) => setAdding(open ? "plus" : null)}>
          <Hint text="Add filter">
            <PopoverTrigger asChild>
              <button type="button" aria-label="Add filter" className="grid size-5 place-items-center rounded-full border border-border text-xs text-muted-foreground outline-none transition-colors hover:bg-(--fog-table-hover) hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50">
                +
              </button>
            </PopoverTrigger>
          </Hint>
          <PopoverContent align="start" className={PANEL}>
            <FieldPicker fields={list} onAdd={add} />
          </PopoverContent>
        </Popover>
      ) : null}

      {conditions.length > 1 && onMatchAllChange ? (
        <span className="flex items-center gap-1 text-xs text-muted-foreground">
          match
          <button type="button" aria-label={matchAll ? "Match all filters (switch to any)" : "Match any filter (switch to all)"} onClick={() => onMatchAllChange(!matchAll)} className="rounded border border-border px-1.5 py-0.5 font-medium outline-none hover:bg-(--fog-table-hover) focus-visible:ring-[3px] focus-visible:ring-ring/50">
            {matchAll ? "ALL" : "ANY"}
          </button>
        </span>
      ) : null}

      {search ? (
        <span className={cn("flex items-center gap-1.5", filtering && "ml-3")}>
          <Hint text="Search">
            <button
              type="button"
              aria-label="Search"
              aria-expanded={searchOpen}
              onClick={() => {
                if (searchOpen) search.onChange("")
                else setTimeout(() => searchBox.current?.focus(), 0)
                setSearchOpen(!searchOpen)
              }}
              className={cn(ICON_BUTTON, "size-6", (searchOpen || search.value) && ICON_BUTTON_ON)}
            >
              <SearchIcon aria-hidden />
            </button>
          </Hint>
          <span className={cn("overflow-hidden transition-[max-width] duration-200 ease-out", searchOpen ? "max-w-48" : "max-w-0")}>
            <input
              ref={searchBox}
              type="search"
              value={search.value}
              placeholder={search.placeholder ?? "Search…"}
              aria-label={search.placeholder?.replace(/…$/, "") ?? "Search"}
              tabIndex={searchOpen ? 0 : -1}
              onChange={(event) => search.onChange(event.target.value)}
              onBlur={() => {
                if (!search.value) setSearchOpen(false)
              }}
              onKeyDown={(event) => {
                if (event.key === "Escape") {
                  event.stopPropagation()
                  search.onChange("")
                  setSearchOpen(false)
                }
              }}
              className="w-48 bg-transparent text-xs outline-none placeholder:text-muted-foreground [&::-webkit-search-cancel-button]:hidden"
            />
          </span>
        </span>
      ) : null}

      {!loading && count !== undefined ? (
        <span role="status" className={cn("text-xs whitespace-nowrap text-muted-foreground tabular-nums", !search && filtering && "ml-3")}>
          {words(count)}
        </span>
      ) : null}

      {filtering ? (
        <button type="button" onClick={() => onConditionsChange?.([])} className="ml-1 rounded text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50">
          Clear filters
        </button>
      ) : null}

      <span className="ml-auto flex items-center gap-1">
        {actions}
        {display ? (
          <Popover>
            <Hint text="Display options">
              <PopoverTrigger asChild>
                <button type="button" aria-label="Display options" className={cn(ICON_BUTTON, displayChanged(display) && ICON_BUTTON_ON)}>
                  <SlidersHorizontalIcon aria-hidden />
                </button>
              </PopoverTrigger>
            </Hint>
            <PopoverContent align="end" className={PANEL}>
              <TableDisplayPanel display={display} />
            </PopoverContent>
          </Popover>
        ) : null}
        {canFilter ? (
          <Popover open={adding === "funnel"} onOpenChange={(open) => setAdding(open ? "funnel" : null)}>
            <Hint text="Filter">
              <PopoverTrigger asChild>
                <button type="button" aria-label="Filter" className={cn(ICON_BUTTON, filtering && ICON_BUTTON_ON)}>
                  <FilterIcon aria-hidden />
                </button>
              </PopoverTrigger>
            </Hint>
            <PopoverContent align="end" className={PANEL}>
              <FieldPicker fields={list} onAdd={add} />
            </PopoverContent>
          </Popover>
        ) : null}
      </span>
    </div>
  )
}

// ── The frame ────────────────────────────────────────────────────────────

export interface TableFrameProps extends React.ComponentProps<"div"> {
  /** The strip: a TableFilterBar. */
  toolbar?: ReactNode
  /** Under the strip, over the table: a BulkBar. */
  bulk?: ReactNode
  /** Under the table: a pager, Show more. */
  footer?: ReactNode
  /**
   * The strip and bulk bar stick to the top of whatever scrolls, and the
   * table's sticky header under them. `top` is how far down they stick
   * (below a page header). Default true.
   */
  sticky?: boolean
  top?: number | string
  /** No card of its own (no border, no rounding): a table already inside one. */
  bare?: boolean
  /** The strip's (and bulk bar's) height as it changes: for a panel beside the table that lines up with it. */
  onChromeResize?: (height: number) => void
}

/**
 * The card a data table sits in, with its strip on top. Give the DataTable
 * `stickyHeader` and its header sticks just under the strip, wherever the
 * strip's height comes to.
 */
export function TableFrame({ toolbar, bulk, footer, sticky = true, top = 0, bare = false, onChromeResize, className, style, children, ...props }: TableFrameProps) {
  const chrome = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(0)
  const report = useRef(onChromeResize)
  useLayoutEffect(() => {
    report.current = onChromeResize
  })
  useLayoutEffect(() => {
    const el = chrome.current
    if (!el || typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(() => {
      const next = el.getBoundingClientRect().height
      setHeight(next)
      report.current?.(next)
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  const offset = typeof top === "number" ? `${top}px` : top
  return (
    <div
      data-slot="table-frame"
      data-bare={bare ? "" : undefined}
      className={cn("bg-(--fog-table-head,var(--color-background))", !bare && "rounded-lg border border-border", className)}
      style={{ ...style, "--fog-table-top": `calc(${offset} + ${Math.max(0, height - 1)}px)` } as React.CSSProperties}
      {...props}
    >
      {toolbar || bulk ? (
        <div ref={chrome} className={cn("z-20 bg-(--fog-table-head,var(--color-background))", !bare && "rounded-t-lg", sticky && "sticky")} style={sticky ? { top: offset } : undefined}>
          {toolbar ? <div className="border-b border-border">{toolbar}</div> : null}
          {bulk}
        </div>
      ) : null}
      {children}
      {footer ? <div className="border-t border-border">{footer}</div> : null}
    </div>
  )
}
