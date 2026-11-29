// fog's data table: a list of records, one per row, with the columns, sort,
// selection, open rows, groups and totals every fog app had each built for
// itself. A real <table> (a caption, scoped headers, aria-sort), drawn from
// fog-table's parts and ordered by fog-table-engine.
//
// Deliberately not a table library: what fog's tables do is this file and
// the engine, and their look is the app's theme, not a library's.
//
// - Sort: in the browser from a column's `sortValue`, or by whoever supplies
//   the rows (a column marked `sortable`, the rows arriving in order). Owned
//   by the caller (`sort`, `onSortChange`, say in the URL) or by the table
//   (`defaultSort`). No sort at all is fine.
// - Rows: `onRowClick` makes the whole row the way in (a click anywhere that
//   isn't a link, button or field inside it, or Enter on the row). Rows are
//   then reachable by keyboard: Tab lands on the table's row, the arrows walk
//   them, Space ticks one. `activeRowKey` marks the row whose detail is open.
// - Selection: checkboxes that only ever act on the rows given (scope them
//   with useRowSelection), a select-all that says "some", shift-click for a
//   run. `mode: "single"` is a radio instead.
// - Detail: a row that opens to show more underneath. Without onRowClick, a
//   click on the row opens it too.
// - Groups under a header row each, collapsible, with subtotal rows; a total
//   row at the foot. Both come from the columns' `total`.
// - States: a skeleton while the first rows load, the error in place of the
//   rows, and "nothing here" not the same words as "none of these match".
// - Narrow: a column can drop out below a width of the table's own box (not
//   the window's: a table beside a sidebar is narrower than the screen), and
//   the whole table can turn into cards below a width.
import * as React from "react"
import { Fragment, useMemo, useRef, useState, type ReactNode } from "react"
import { ArrowDownIcon, ArrowUpIcon, ChevronDownIcon, ChevronRightIcon, ChevronsUpDownIcon, EyeOffIcon, ListFilterIcon, XIcon } from "lucide-react"
import { measureElement, observeElementRect, useVirtualizer, useWindowVirtualizer, type Virtualizer } from "@tanstack/react-virtual"
import { cn } from "cn"
import { Checkbox } from "@/fog-ui/fog/checkbox"
import { Table, TableBody, TableCaption, TableCell, TableFooter, TableHead, TableHeader, TableRow, type TableDensity } from "@/fog-ui/fog/table"
import { ROW_CLASS, ROW_CLASS_STILL, cellClass } from "@/fog-ui/fog/table-classes"
import {
  NONE,
  columnLabel,
  compareFacets,
  groupRows,
  isSortable,
  nextSort,
  rangeIds,
  selectionState,
  sortRows,
  toggleId,
  withIds,
  type EngineColumn,
  type FacetCount,
  type Filters,
  type SortDirection,
  type SortState,
} from "@/fog-ui/fog/table-engine"
import { useControllable } from "@/fog-ui/fog/table-state"
import { Skeleton } from "@/fog-ui/ui/skeleton"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/fog-ui/ui/dropdown-menu"

/** A width of the table's own box, as Tailwind's container sizes name them (md = 28rem, 3xl = 48rem). */
export type ContainerSize = "xs" | "sm" | "md" | "lg" | "xl" | "2xl" | "3xl" | "4xl" | "5xl" | "6xl" | "7xl"

// Written out whole so Tailwind finds them.
const HIDE_BELOW: Record<ContainerSize, string> = {
  xs: "hidden @xs:table-cell",
  sm: "hidden @sm:table-cell",
  md: "hidden @md:table-cell",
  lg: "hidden @lg:table-cell",
  xl: "hidden @xl:table-cell",
  "2xl": "hidden @2xl:table-cell",
  "3xl": "hidden @3xl:table-cell",
  "4xl": "hidden @4xl:table-cell",
  "5xl": "hidden @5xl:table-cell",
  "6xl": "hidden @6xl:table-cell",
  "7xl": "hidden @7xl:table-cell",
}

const CONTAINER_PX: Record<ContainerSize, number> = {
  xs: 320, sm: 384, md: 448, lg: 512, xl: 576, "2xl": 672, "3xl": 768, "4xl": 896, "5xl": 1024, "6xl": 1152, "7xl": 1280,
}

export interface Column<Row> extends EngineColumn<Row> {
  header: ReactNode
  /** The column's name in menus (columns, filters) when `header` isn't plain text. */
  label?: string
  /** Can be hidden from the columns menu or the header menu. Default true. */
  hideable?: boolean
  cell: (row: Row) => ReactNode
  /** The column's name for a screen reader when the header is an icon, or nothing. */
  srHeader?: string
  align?: "left" | "center" | "right"
  /** Figures: right-aligned, in tabular numerals, so a column of them lines up. */
  numeric?: boolean
  /** Cut long text to one line with an ellipsis. In a `fixed` table, give one column this. */
  truncate?: boolean
  /** On the header and every cell: a width (`w-32`), a colour. */
  className?: string
  headerClassName?: string
  cellClassName?: string | ((row: Row) => string | undefined)
  /** Leave the column out where the table's box is narrower than this. */
  hideBelow?: ContainerSize
  /**
   * Stays in view as the table scrolls sideways (a budget's category names).
   * Only the first column can; the tick and detail columns stick with it.
   */
  sticky?: "left"
  /**
   * What the column says in a total row: under each group (group.totals),
   * and at the foot of the table (totals). The first column usually says
   * "Total"; a figure column adds its rows up.
   */
  total?: (rows: readonly Row[], group?: string) => ReactNode
}

export interface Selection<Row> {
  /** The ticked ids. Keep them to the rows given (useRowSelection does). */
  selected: readonly string[]
  onChange: (ids: string[]) => void
  /** One row's checkbox name for a screen reader: "Select Rent, 1 May". */
  rowLabel: (row: Row) => string
  allLabel?: string
  /** "single" ticks one row at a time, with a radio. Default "multiple". */
  mode?: "multiple" | "single"
  /** A row that can't be ticked gets no box. */
  selectable?: (row: Row) => boolean
}

export interface Grouping<Row> {
  /** The group a row belongs to; several, and it is listed under each. */
  of: (row: Row) => string | readonly string[]
  /** What the group's header row says. Default: the key. */
  header?: (key: string, rows: readonly Row[]) => ReactNode
  /** The groups' order. Default: as the sorted rows first bring each up. */
  order?: readonly string[] | ((a: string, b: string) => number)
  /** A header that folds its rows away, saying how many it holds. */
  collapsible?: boolean
  /** The folded groups' keys, when the caller owns them ("Collapse all"). */
  collapsed?: readonly string[]
  defaultCollapsed?: readonly string[]
  onCollapsedChange?: (keys: readonly string[]) => void
  /** A subtotal row under each group, from the columns' `total`. */
  totals?: boolean
  /**
   * Figures on the group's header row itself, by column key (a balance
   * sheet's section totals). The header's words then sit in the first
   * column instead of spanning the row.
   */
  cells?: (key: string, rows: readonly Row[]) => Partial<Record<string, ReactNode>>
  /**
   * Groups within groups (a balance sheet: Assets › Cash › each account).
   * `of` names the innermost group; `parent` names a group's parent, or
   * null at the top. A parent's header, subtotal, figures, fold and box
   * cover every row beneath it.
   */
  parent?: (key: string) => string | null | undefined
  /** Attributes for a group's header row: a data-* marker, a class. */
  rowProps?: (key: string, rows: readonly Row[]) => { className?: string } & Partial<Record<`data-${string}`, string>>
}

export interface DataTableProps<Row> {
  columns: readonly Column<Row>[]
  rows: readonly Row[]
  /** A row's id. `index` is its place in `rows`, for rows with no id of their own (query results). */
  rowKey: (row: Row, index: number) => string
  /**
   * The rows already arrive in `sort` order (sorted and paged by the caller,
   * or the server): headers still show and change the sort, but the table
   * never reorders the rows itself.
   */
  manualSort?: boolean
  /** What the table holds, for a screen reader. Shown only to one. */
  caption: string

  sort?: SortState | null
  defaultSort?: SortState | null
  onSortChange?: (sort: SortState | null) => void
  /** A third click on a header returns to the order the rows came in. */
  sortClearable?: boolean

  selection?: Selection<Row>

  onRowClick?: (row: Row, event: React.MouseEvent | React.KeyboardEvent) => void
  /** A double click on a row (not on a control in it): open it in full, say, where a click selects. */
  onRowDoubleClick?: (row: Row, event: React.MouseEvent) => void
  /** The row that is open somewhere else (a side panel, a drawer): highlighted. */
  activeRowKey?: string | null
  /** Called as the arrow keys move between rows, with the row they land on. */
  onRowFocus?: (row: Row) => void
  /** Escape on a row: close what the active row opened (a peek, a panel). */
  onRowEscape?: (row: Row) => void
  rowClassName?: (row: Row) => string | undefined

  /** More about a row, opened underneath it. Return null for a row with nothing more. */
  detail?: (row: Row) => ReactNode
  expanded?: readonly string[]
  defaultExpanded?: readonly string[]
  onExpandedChange?: (keys: readonly string[]) => void

  group?: Grouping<Row>
  /** A total row at the foot of the table, from the columns' `total`. */
  totals?: boolean

  /** The rows on show are being fetched again: a thin bar over the table, and the rows stay. */
  refreshing?: boolean
  /** The rows haven't come yet: a skeleton, unless some rows are already shown. */
  loading?: boolean
  skeletonRows?: number
  /** Shown in place of the rows. Bring a retry with it. */
  error?: ReactNode
  /** No rows at all. */
  empty?: ReactNode
  /** No rows match the search or filters (`filtered`). */
  noMatch?: ReactNode
  filtered?: boolean

  density?: TableDensity
  inset?: boolean
  /** Fixed layout: the table fits its box; columns take their `w-` classes. */
  fixed?: boolean
  /** Scroll sideways inside the table's box when it's too wide. Default true; off for a sticky header. */
  scroll?: boolean
  /**
   * Header sticks to the top of whatever scrolls. `--fog-table-top` moves it
   * down (below a sticky toolbar), `--fog-table-head` is its background.
   */
  stickyHeader?: boolean
  /** Each row as a card instead, where the table's box is narrower than `cardBelow`. */
  card?: (row: Row) => ReactNode
  cardBelow?: ContainerSize
  /**
   * Draw only the rows in view (plus a few either side), for a table of
   * thousands. The table scrolls the page, or its own box when given a
   * `maxHeight` (its header then sticks inside it). Rows are measured as
   * they draw, so they may differ in height; `rowHeight` is the first guess.
   * A grouped table, one with detail rows, or cards draw every row.
   */
  virtual?: boolean | { maxHeight?: string; rowHeight?: number; overscan?: number }
  /** Keys of the columns not drawn (a column menu, saved preferences). A hidden column still sorts. */
  hiddenColumns?: readonly string[]
  onHiddenColumnsChange?: (keys: readonly string[]) => void
  /**
   * A menu on each column's header: sort either way, hide the column, and,
   * given `filter` (useTableFilter's result fits), tick the column's facet
   * values with their counts.
   */
  columnMenu?: boolean | { filter?: ColumnMenuFilter }
  /** Draw the column headers. Off for a short list that reads without them; the caption still names the table. */
  headerRow?: boolean
  className?: string
  tableClassName?: string
}

/** What a header menu filters with: useTableFilter's result has this shape. */
export interface ColumnMenuFilter {
  facets: (column: string) => FacetCount[]
  filters: Filters
  toggle: (column: string, value: string) => void
  formatValue?: (column: string, value: string) => ReactNode
}

const INTERACTIVE = "a,button,input,select,textarea,label,summary,[role=button],[role=checkbox],[role=radio],[role=menuitem],[role=switch],[contenteditable=true],[data-row-click=ignore]"

/** A click that landed on a control inside the row, or ended a text selection: not a row click. */
function ownClick(event: React.MouseEvent<HTMLElement>): boolean {
  const target = event.target as Element
  const hit = target.closest(INTERACTIVE)
  if (hit && hit !== event.currentTarget && event.currentTarget.contains(hit)) return true
  const selection = typeof window !== "undefined" ? window.getSelection() : null
  return Boolean(selection && !selection.isCollapsed && event.currentTarget.contains(selection.anchorNode))
}

function alignClass<Row>(column: Column<Row>): string | undefined {
  const align = column.align ?? (column.numeric ? "right" : undefined)
  return cn(align === "right" && "text-right", align === "center" && "text-center", column.numeric && "tabular-nums")
}

function useBoxWidth(ref: React.RefObject<HTMLElement | null>, on: boolean): number | null {
  const [width, setWidth] = useState<number | null>(null)
  React.useLayoutEffect(() => {
    const el = ref.current
    if (!on || !el || typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width
      if (w) setWidth(w)
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [ref, on])
  return width
}

// ── Rows ────────────────────────────────────────────────────────────────
//
// A long table is its rows, so a row is its own memoised component that
// takes plain values (ticked, active, open, the tab stop) and one stable set
// of handlers: ticking a box, an arrow key or a click redraws the rows whose
// values changed, not all of them. Columns are part of a row's input, so a
// page with a long table defines them once (outside the component, or in
// useMemo), or every render of the page redraws every row.

/** A column's classes, worked out once per `columns`. */
interface CellSpec<Row> {
  column: Column<Row>
  className: string
}

interface RowApi<Row> {
  click: (row: Row, id: string, event: React.MouseEvent<HTMLTableRowElement>) => void
  doubleClick: (row: Row, event: React.MouseEvent<HTMLTableRowElement>) => void
  focus: (id: string) => void
  tick: (id: string, shift: boolean) => void
  open: (id: string) => void
}

interface DataRowProps<Row> {
  row: Row
  id: string
  cells: readonly CellSpec<Row>[]
  className: string
  selected: boolean
  active: boolean
  open: boolean
  /** -1, 0 (the row Tab lands on), or undefined when rows aren't focusable. */
  tabIndex: number | undefined
  clickable: boolean
  /** "check" | "radio" | "blank" (a selectable table, this row not) | "none". */
  box: "check" | "radio" | "blank" | "none"
  boxLabel: string
  radioName: string
  /** 0 = no detail column; 1 = the column with nothing to open; 2 = a panel to open. */
  disclosure: 0 | 1 | 2
  panel: ReactNode
  columnCount: number
  cellClass: string
  api: RowApi<Row>
  /** Virtual tables: the row's place among all rows, and the virtualiser's measuring ref. */
  index?: number
  measureRef?: (el: HTMLTableRowElement | null) => void
  /** The lead cells stick to the left: where each starts. */
  stick?: StickyLefts
}

/** Where the tick, detail and first column cells sit when the first column sticks. */
interface StickyLefts {
  box: string
  disclose: string
  first: string
}

const STUCK = "sticky z-[1] shadow-[inset_-1px_0_0_var(--color-border)]"

const CHECK_CELL = "w-10 align-top [&>button]:mt-0.5"
const DISCLOSE_CELL = "w-8 !px-1 align-top"
const KEYBOARD_ROW = "outline-none focus-visible:bg-(--fog-table-hover) focus-visible:shadow-[inset_2px_0_0_var(--color-ring)]"

function DataRowImpl<Row>(props: DataRowProps<Row>) {
  const { row, id, cells, selected, active, open, tabIndex, clickable, box, boxLabel, disclosure, panel, api, cellClass: base, index, measureRef, radioName, columnCount, stick } = props
  return (
    <>
      <tr
        ref={measureRef}
        data-index={index}
        aria-rowindex={index === undefined ? undefined : index + 2}
        data-slot="table-row"
        data-row-key={id}
        data-state={selected ? "selected" : undefined}
        data-active={active ? "" : undefined}
        aria-current={active ? "true" : undefined}
        tabIndex={tabIndex}
        onFocus={tabIndex !== undefined ? (event) => event.target === event.currentTarget && api.focus(id) : undefined}
        onClick={clickable ? (event) => api.click(row, id, event) : undefined}
        onDoubleClick={clickable ? (event) => api.doubleClick(row, event) : undefined}
        className={props.className}
      >
        {box !== "none" ? (
          <td data-slot="table-cell" data-sticky={stick ? "" : undefined} style={stick ? { left: stick.box } : undefined} className={cn(base, CHECK_CELL, stick && STUCK)}>
            {box === "radio" ? (
              <input type="radio" name={radioName} className="size-4 accent-primary" aria-label={boxLabel} checked={selected} onChange={() => api.tick(id, false)} />
            ) : box === "check" ? (
              <Checkbox
                aria-label={boxLabel}
                checked={selected}
                // No preventDefault: the box's own toggle is the state the
                // table moves to, and a cancelled click would undo it after
                // React has drawn it.
                onClick={(event) => api.tick(id, event.shiftKey)}
              />
            ) : null}
          </td>
        ) : null}
        {disclosure ? (
          <td data-slot="table-cell" data-sticky={stick ? "" : undefined} style={stick ? { left: stick.disclose } : undefined} className={cn(base, DISCLOSE_CELL, stick && STUCK)}>
            {disclosure === 2 ? (
              <button
                type="button"
                aria-expanded={open}
                aria-label={open ? "Hide details" : "Show details"}
                onClick={() => api.open(id)}
                className="grid size-6 place-items-center rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                <ChevronRightIcon aria-hidden className={open ? "size-4 rotate-90 transition-transform" : "size-4 transition-transform"} />
              </button>
            ) : null}
          </td>
        ) : null}
        {cells.map(({ column, className }, i) => {
          const own = typeof column.cellClassName === "function" ? column.cellClassName(row) : undefined
          const stuck = stick && i === 0
          return (
            <td
              key={column.key}
              data-slot="table-cell"
              data-sticky={stuck ? "" : undefined}
              style={stuck ? { left: stick.first } : undefined}
              className={own || stuck ? cn(className, stuck && STUCK, own) : className}
            >
              {column.cell(row)}
            </td>
          )
        })}
      </tr>
      {open ? (
        <tr data-slot="table-row" className={cn(ROW_CLASS_STILL, "bg-(--fog-table-band)")}>
          <td data-slot="table-cell" colSpan={columnCount} className={cn(base, "py-3")}>
            {panel}
          </td>
        </tr>
      ) : null}
    </>
  )
}

const DataRow = React.memo(DataRowImpl) as typeof DataRowImpl

/** One thing a grouped table draws: a group's header, its rows, or its subtotal. */
type LayoutEntry<Row> = { type: "header" | "rows" | "total"; key: string; depth: number; rows: readonly Row[] }

// ── Virtual rows ────────────────────────────────────────────────────────
//
// Two small components, one per way of scrolling, because a hook can't be
// chosen at run time. Each draws a spacer row above and below the rows in
// view, so the table keeps its full height and the scrollbar tells the truth.

type AnyVirtualizer = Virtualizer<Element | Window, HTMLTableRowElement>

interface VirtualRowsProps {
  count: number
  rowHeight: number
  overscan: number
  columnCount: number
  /** The table's own box: the scroller in box mode, where the rows start in window mode. */
  scrollBox: HTMLDivElement | null
  /** Draw row `index`, with the ref that measures it. */
  draw: (index: number, measure: (el: HTMLTableRowElement | null) => void) => ReactNode
  /** Hands the virtualiser up, so the keyboard can scroll a row into view. */
  onReady: (virtualizer: AnyVirtualizer) => void
}

function Spacers({ virtualizer, columnCount, draw, offset = 0 }: { virtualizer: AnyVirtualizer; columnCount: number; draw: VirtualRowsProps["draw"]; offset?: number }) {
  const items = virtualizer.getVirtualItems()
  const before = items.length ? items[0]!.start - offset : 0
  const after = items.length ? virtualizer.getTotalSize() - items[items.length - 1]!.end : 0
  return (
    <>
      {before > 0 ? (
        <tr aria-hidden style={{ height: before }}>
          <td colSpan={columnCount} className="p-0" />
        </tr>
      ) : null}
      {items.map((item) => draw(item.index, virtualizer.measureElement))}
      {after > 0 ? (
        <tr aria-hidden style={{ height: after }}>
          <td colSpan={columnCount} className="p-0" />
        </tr>
      ) : null}
    </>
  )
}

// Module-level, so the virtualiser sees the same function every render (a
// new one re-subscribes, reports, and redraws, forever).
const observeBoxRect: typeof observeElementRect = (instance, report) =>
  observeElementRect(instance, (rect) => report(rect.height > 0 ? rect : { width: rect.width, height: 800 }))

// A row that measures 0 (nothing has a size in jsdom) keeps its estimate;
// taking the 0 would fit every row in view and redraw until React gives up.
const measureRow: typeof measureElement<HTMLTableRowElement> = (el, entry, instance) => {
  const size = measureElement(el, entry, instance)
  return size > 0 ? size : instance.options.estimateSize(instance.indexFromElement(el))
}

function BoxRows({ count, rowHeight, overscan, columnCount, scrollBox, draw, onReady }: VirtualRowsProps) {
  // react-virtual keeps its own state outside React; these components are
  // small and redraw with it, which is all the compiler's warning is about.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer<HTMLDivElement, HTMLTableRowElement>({
    count,
    getScrollElement: () => scrollBox,
    estimateSize: () => rowHeight,
    overscan,
    // Before the box is measured (the first paint), or where nothing has a
    // size (a test in jsdom), draw a screenful rather than nothing.
    initialRect: { width: 0, height: 800 },
    observeElementRect: observeBoxRect,
    measureElement: measureRow,
  })
  React.useLayoutEffect(() => {
    onReady(virtualizer as unknown as AnyVirtualizer)
  })
  return <Spacers virtualizer={virtualizer as unknown as AnyVirtualizer} columnCount={columnCount} draw={draw} />
}

function WindowRows({ count, rowHeight, overscan, columnCount, scrollBox, draw, onReady }: VirtualRowsProps) {
  // Where the rows start on the page, so the window's scroll lines up with
  // them; measured again whenever the page above them changes size.
  const [margin, setMargin] = useState(0)
  React.useEffect(() => {
    const body = scrollBox?.querySelector("tbody")
    if (!body || typeof ResizeObserver === "undefined") return
    const measure = () => setMargin(body.getBoundingClientRect().top + window.scrollY)
    const observer = new ResizeObserver(measure)
    observer.observe(document.body)
    return () => observer.disconnect()
  }, [scrollBox])
  const virtualizer = useWindowVirtualizer<HTMLTableRowElement>({
    count,
    estimateSize: () => rowHeight,
    overscan,
    scrollMargin: margin,
    initialRect: { width: 0, height: 800 },
    measureElement: measureRow,
  })
  React.useLayoutEffect(() => {
    onReady(virtualizer as unknown as AnyVirtualizer)
  })
  return <Spacers virtualizer={virtualizer as unknown as AnyVirtualizer} columnCount={columnCount} draw={draw} offset={margin} />
}

export function DataTable<Row>(props: DataTableProps<Row>) {
  const {
    columns, rows, rowKey, caption, selection, onRowClick, activeRowKey, onRowFocus, onRowEscape, rowClassName, detail, group, totals,
    loading, skeletonRows = 5, error, empty, noMatch, filtered, density = "default", inset = true, fixed = false,
    scroll = true, stickyHeader = false, card, cardBelow = "xl", className, tableClassName,
  } = props

  const [sort, setSort] = useControllable(props.sort, props.defaultSort ?? null, props.onSortChange)
  const [expanded, setExpanded] = useControllable<readonly string[]>(props.expanded, props.defaultExpanded ?? [], props.onExpandedChange)
  const [collapsed, setCollapsed] = useControllable<readonly string[]>(group?.collapsed, group?.defaultCollapsed ?? [], group?.onCollapsedChange)
  const [hidden, setHidden] = useControllable<readonly string[]>(props.hiddenColumns, [], props.onHiddenColumnsChange)
  // Every column sorts; only the shown ones draw.
  const shown = useMemo(() => (hidden.length ? columns.filter((c) => !hidden.includes(c.key)) : columns), [columns, hidden])
  const anchor = useRef<string | null>(null)
  const radioName = React.useId()
  const [focusKey, setFocusKey] = useState<string | null>(null)
  const box = useRef<HTMLDivElement>(null)
  // The box as state too, for virtual rows: a parent's ref is attached after
  // its children's layout effects run, so a ref alone reads null on mount.
  const [boxElement, setBoxElement] = useState<HTMLDivElement | null>(null)
  const boxRef = React.useCallback((el: HTMLDivElement | null) => {
    box.current = el
    setBoxElement(el)
  }, [])
  const width = useBoxWidth(box, Boolean(card))
  const asCards = Boolean(card) && width !== null && width < CONTAINER_PX[cardBelow]
  const virtualOptions = props.virtual ? (props.virtual === true ? {} : props.virtual) : null
  const virtual = Boolean(virtualOptions) && !group && !detail && !asCards
  const boxed = virtual && Boolean(virtualOptions?.maxHeight)
  const virtualizer = useRef<AnyVirtualizer | null>(null)

  const keyOf = useMemo(() => {
    const place = new Map<Row, number>()
    rows.forEach((row, i) => {
      if (!place.has(row)) place.set(row, i)
    })
    return (row: Row) => rowKey(row, place.get(row) ?? -1)
  }, [rows, rowKey])
  const sorted = useMemo(() => (props.manualSort ? [...rows] : sortRows(rows, columns, sort)), [props.manualSort, rows, columns, sort])
  const groups = useMemo(() => {
    if (!group) return [{ key: "", rows: sorted }]
    const order = group.order
    const compare = typeof order === "function" ? order : order ? compareFacets(order) : undefined
    return groupRows(sorted, group.of, compare)
  }, [group, sorted])
  // Every row's id once, and the rows by id, for the keyboard and the boxes.
  const byId = useMemo(() => {
    const map = new Map<string, Row>()
    for (const row of sorted) {
      const id = keyOf(row)
      if (!map.has(id)) map.set(id, row)
    }
    return map
  }, [sorted, keyOf])
  const selectable = selection?.selectable
  const shownIds = useMemo(() => {
    const ids: string[] = []
    const seen = new Set<string>()
    for (const g of groups) for (const row of g.rows) {
      const id = keyOf(row)
      if (!seen.has(id) && (selectable?.(row) ?? true)) {
        seen.add(id)
        ids.push(id)
      }
    }
    return ids
  }, [groups, keyOf, selectable])
  const shownSet = useMemo(() => new Set(shownIds), [shownIds])
  const selectedSet = useMemo(() => new Set(selection?.selected ?? []), [selection?.selected])
  const expandedSet = useMemo(() => new Set(expanded), [expanded])
  const collapsedSet = useMemo(() => new Set(collapsed), [collapsed])
  const single = selection?.mode === "single"
  // Rows that open something, or can be ticked, are reachable by keyboard:
  // Enter opens, Space ticks, ⌘A ticks all, Escape lets go.
  const keyboard = Boolean(onRowClick) || Boolean(detail) || Boolean(selection) || Boolean(props.onRowDoubleClick)
  // The grouped table as one list of what to draw, in order: each group's
  // header (once, at its depth), its rows, its subtotal after the last of
  // its rows. Groups within groups come from `group.parent`. Both the
  // drawing and the keyboard read this list, so they never disagree.
  const layout = useMemo<LayoutEntry<Row>[]>(() => {
    if (!group) return [{ type: "rows", key: "", rows: sorted, depth: 0 }]
    const parentOf = group.parent
    const chainOf = (key: string): string[] => {
      const chain = [key]
      const seen = new Set(chain)
      let up = parentOf?.(key)
      while (up && !seen.has(up)) {
        chain.unshift(up)
        seen.add(up)
        up = parentOf?.(up)
      }
      return chain
    }
    const leaves = groups.map((g, i) => ({ ...g, chain: chainOf(g.key), i }))
    if (parentOf) {
      // Siblings sit together under their parents, in the order each first appears.
      const first = new Map<string, number>()
      for (const leaf of leaves) for (const key of leaf.chain) if (!first.has(key)) first.set(key, leaf.i)
      leaves.sort((a, b) => {
        for (let d = 0; d < Math.max(a.chain.length, b.chain.length); d++) {
          const x = a.chain[d]
          const y = b.chain[d]
          if (x === y) continue
          if (x === undefined) return -1
          if (y === undefined) return 1
          return first.get(x)! - first.get(y)!
        }
        return 0
      })
    }
    // Every row under each group, its own and its descendants'.
    const members = new Map<string, Row[]>()
    for (const leaf of leaves) for (const key of leaf.chain) members.set(key, [...(members.get(key) ?? []), ...leaf.rows])
    const last = new Map<string, number>()
    leaves.forEach((leaf, i) => leaf.chain.forEach((key) => last.set(key, i)))
    const out: LayoutEntry<Row>[] = []
    const drawn = new Set<string>()
    leaves.forEach((leaf, i) => {
      leaf.chain.forEach((key, depth) => {
        if (drawn.has(key)) return
        drawn.add(key)
        const hiddenBy = leaf.chain.slice(0, depth).some((up) => collapsedSet.has(up))
        if (!hiddenBy) out.push({ type: "header", key, depth, rows: members.get(key)! })
      })
      if (!leaf.chain.some((key) => collapsedSet.has(key))) out.push({ type: "rows", key: leaf.key, rows: leaf.rows, depth: leaf.chain.length - 1 })
      // Close every group whose last rows these were, innermost first.
      for (let depth = leaf.chain.length - 1; depth >= 0; depth--) {
        const key = leaf.chain[depth]!
        if (last.get(key) !== i) continue
        if (!leaf.chain.slice(0, depth + 1).some((up) => collapsedSet.has(up))) out.push({ type: "total", key, depth, rows: members.get(key)! })
      }
    })
    return out
  }, [group, groups, sorted, collapsedSet])
  const visibleOrder = useMemo(() => layout.flatMap((entry) => (entry.type === "rows" ? entry.rows.map(keyOf) : [])), [layout, keyOf])
  const visibleSet = useMemo(() => new Set(visibleOrder), [visibleOrder])
  const tabKey = focusKey && visibleSet.has(focusKey) ? focusKey : activeRowKey && visibleSet.has(activeRowKey) ? activeRowKey : visibleOrder[0]
  const columnCount = shown.length + (selection ? 1 : 0) + (detail ? 1 : 0)
  const stick = useMemo<StickyLefts | undefined>(
    () =>
      shown[0]?.sticky === "left"
        ? { box: "0", disclose: selection ? "2.5rem" : "0", first: `${(selection ? 2.5 : 0) + (detail ? 2 : 0)}rem` }
        : undefined,
    [shown, selection, detail],
  )
  const hasTotals = shown.some((c) => c.total)
  const baseCell = cellClass(density, inset)

  // Each column's classes, once per `columns`, not once per cell.
  const cells = useMemo<CellSpec<Row>[]>(
    () =>
      shown.map((column) => ({
        column,
        className: cn(
          baseCell,
          alignClass(column),
          column.truncate && "max-w-0 truncate whitespace-nowrap",
          column.hideBelow && HIDE_BELOW[column.hideBelow],
          column.className,
          typeof column.cellClassName === "string" ? column.cellClassName : undefined,
        ),
      })),
    [shown, baseCell],
  )
  const rowBase = useMemo(
    () => ({
      plain: ROW_CLASS,
      clickable: cn(ROW_CLASS, "cursor-pointer", keyboard && KEYBOARD_ROW),
    }),
    [keyboard],
  )

  function toggleRow(id: string, shift: boolean) {
    if (!selection) return
    if (single) {
      selection.onChange(selectedSet.has(id) ? [] : [id])
      return
    }
    if (shift && anchor.current) {
      const run = rangeIds(visibleOrder.filter((each) => shownSet.has(each)), anchor.current, id)
      selection.onChange(withIds(selection.selected, run, !selectedSet.has(id)))
    } else {
      selection.onChange(toggleId(selection.selected, id))
    }
    anchor.current = id
  }

  // Rows with details to open, for "show every row's details".
  const openable = useMemo(() => {
    if (!detail) return []
    const ids: string[] = []
    for (const row of sorted) {
      const panel = detail(row)
      if (panel !== null && panel !== undefined) ids.push(keyOf(row))
    }
    return ids
  }, [detail, sorted, keyOf])
  const allOpen = openable.length > 0 && openable.every((id) => expandedSet.has(id))

  function toggleOpen(id: string) {
    setExpanded(expandedSet.has(id) ? expanded.filter((k) => k !== id) : [...expanded, id])
  }

  // The rows' handlers, the same object for the table's life, reading the
  // latest props and state when called, so a row's memo never sees a new one.
  const onRowDoubleClick = props.onRowDoubleClick
  const latest = useRef({ toggleRow, toggleOpen, onRowClick, onRowDoubleClick })
  React.useLayoutEffect(() => {
    latest.current = { toggleRow, toggleOpen, onRowClick, onRowDoubleClick }
  })
  const [api] = useState<RowApi<Row>>(() => ({
    click: (row, id, event) => {
      if (ownClick(event)) return
      if (latest.current.onRowClick) latest.current.onRowClick(row, event)
      else latest.current.toggleOpen(id)
    },
    doubleClick: (row, event) => {
      if (ownClick(event)) return
      latest.current.onRowDoubleClick?.(row, event)
    },
    focus: (id) => setFocusKey(id),
    tick: (id, shift) => latest.current.toggleRow(id, shift),
    open: (id) => latest.current.toggleOpen(id),
  }))

  function rowsKeyDown(event: React.KeyboardEvent<HTMLTableElement>) {
    if (!keyboard) return
    const tr = (event.target as Element).closest?.("tr[data-row-key]")
    if (!tr || tr !== event.target) return
    const key = tr.getAttribute("data-row-key")!
    const index = visibleOrder.indexOf(key)
    const move = (to: number) => {
      const next = visibleOrder[Math.max(0, Math.min(visibleOrder.length - 1, to))]
      if (next === undefined || next === key) return
      event.preventDefault()
      setFocusKey(next)
      const table = event.currentTarget
      const find = () => [...table.querySelectorAll<HTMLElement>("tr[data-row-key]")].find((each) => each.getAttribute("data-row-key") === next)
      const el = find()
      if (el) {
        el.focus()
        el.scrollIntoView?.({ block: "nearest" })
      } else if (virtual && virtualizer.current) {
        // Not drawn yet: scroll it into view, then focus it once it is.
        virtualizer.current.scrollToIndex(visibleOrder.indexOf(next), { align: "auto" })
        requestAnimationFrame(() => requestAnimationFrame(() => find()?.focus()))
      }
      const row = byId.get(next)
      if (row !== undefined) onRowFocus?.(row)
    }
    const row = byId.get(key)
    if (event.key === "ArrowDown") move(index + 1)
    else if (event.key === "ArrowUp") move(index - 1)
    else if (event.key === "Home") move(0)
    else if (event.key === "End") move(visibleOrder.length - 1)
    else if (event.key === "Enter" && row !== undefined) {
      event.preventDefault()
      if (onRowClick) onRowClick(row, event)
      else if (detail && detail(row) !== null && detail(row) !== undefined) toggleOpen(key)
    } else if (event.key === "Escape" && onRowEscape && row !== undefined) {
      event.preventDefault()
      onRowEscape(row)
    } else if (event.key === "Escape" && selection && !single && selectedSet.size > 0) {
      // Escape lets go of the ticked rows (only those on show: others aren't ticked).
      event.preventDefault()
      selection.onChange(withIds(selection.selected, shownIds, false))
    } else if (event.key.toLowerCase() === "a" && (event.metaKey || event.ctrlKey) && selection && !single) {
      // ⌘A / Ctrl+A on a row ticks every row shown, as in a file list.
      event.preventDefault()
      selection.onChange(withIds(selection.selected, shownIds, true))
    } else if (event.key === " " && selection && row !== undefined && (selection.selectable?.(row) ?? true)) {
      event.preventDefault()
      toggleRow(key, event.shiftKey)
    }
  }

  const menuFilter = typeof props.columnMenu === "object" ? props.columnMenu.filter : undefined
  const headerMenu = (column: Column<Row>, right: boolean) => {
    if (!props.columnMenu) return null
    const sortable = isSortable(column)
    const canHide = (column.hideable ?? true) && shown.length > 1
    const facets = column.facet && menuFilter ? menuFilter.facets(column.key) : []
    const ticked = menuFilter?.filters[column.key] ?? []
    if (!sortable && !canHide && !facets.length) return null
    const name = columnLabel(column)
    const active = sort?.key === column.key
    return (
      // Not modal: the table stays readable and scrollable around the menu.
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger
          aria-label={ticked.length ? `${name}: options, filtered` : `${name}: options`}
          className={cn(
            // Out of the way until the header is pointed at or tabbed to (always there on touch, and when filtering).
            "inline-grid size-5 shrink-0 place-items-center rounded-sm text-muted-foreground opacity-0 outline-none group-hover/head:opacity-60 group-focus-within/head:opacity-60 pointer-coarse:opacity-60 hover:bg-(--fog-table-hover) hover:text-foreground hover:opacity-100 focus-visible:opacity-100 focus-visible:ring-[3px] focus-visible:ring-ring/50 data-[state=open]:opacity-100",
            ticked.length > 0 && "text-foreground opacity-100",
          )}
        >
          {ticked.length ? <ListFilterIcon aria-hidden className="size-3" /> : <ChevronDownIcon aria-hidden className="size-3" />}
        </DropdownMenuTrigger>
        <DropdownMenuContent align={right ? "end" : "start"} className="min-w-44 normal-case tracking-normal">
          {sortable ? (
            <>
              <DropdownMenuItem onSelect={() => setSort({ key: column.key, direction: "asc" })}>
                <ArrowUpIcon aria-hidden />
                Sort ascending
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setSort({ key: column.key, direction: "desc" })}>
                <ArrowDownIcon aria-hidden />
                Sort descending
              </DropdownMenuItem>
              {active && props.sortClearable ? (
                <DropdownMenuItem onSelect={() => setSort(null)}>
                  <XIcon aria-hidden />
                  Clear sort
                </DropdownMenuItem>
              ) : null}
            </>
          ) : null}
          {facets.length ? (
            <>
              {sortable ? <DropdownMenuSeparator /> : null}
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <ListFilterIcon aria-hidden />
                  {ticked.length ? `Filter (${ticked.length})` : "Filter"}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="max-h-72 min-w-44 overflow-y-auto">
                  {facets.map((facet) => (
                    <DropdownMenuCheckboxItem
                      key={facet.value}
                      checked={ticked.includes(facet.value)}
                      // Stay open: a filter is often several values.
                      onSelect={(event) => event.preventDefault()}
                      onCheckedChange={() => menuFilter!.toggle(column.key, facet.value)}
                    >
                      <span className="min-w-0 flex-1 truncate">
                        {facet.value === NONE ? "None" : (menuFilter!.formatValue?.(column.key, facet.value) ?? facet.value)}
                      </span>
                      <span className="ml-auto pl-3 text-xs text-muted-foreground tabular-nums">{facet.count}</span>
                    </DropdownMenuCheckboxItem>
                  ))}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            </>
          ) : null}
          {canHide ? (
            <>
              {sortable || facets.length ? <DropdownMenuSeparator /> : null}
              <DropdownMenuItem onSelect={() => setHidden([...hidden, column.key])}>
                <EyeOffIcon aria-hidden />
                Hide column
              </DropdownMenuItem>
            </>
          ) : null}
        </DropdownMenuContent>
      </DropdownMenu>
    )
  }

  const sortIcon = (column: Column<Row>) => {
    const active = sort?.key === column.key
    if (!active) return <ChevronsUpDownIcon aria-hidden className="size-3 opacity-40" />
    return sort.direction === "asc" ? <ArrowUpIcon aria-hidden className="size-3" /> : <ArrowDownIcon aria-hidden className="size-3" />
  }

  const selectAll = selection && !single ? (
    <Checkbox
      aria-label={selection.allLabel ?? "Select every row shown"}
      checked={selectionState(selection.selected, shownIds)}
      disabled={shownIds.length === 0}
      onCheckedChange={(checked) => selection.onChange(withIds(selection.selected, shownIds, checked === true))}
    />
  ) : null

  const cardBox = (row: Row, id: string) => {
    if (!selection || !(selection.selectable?.(row) ?? true)) return null
    const ticked = selectedSet.has(id)
    return single ? (
      <input type="radio" name={radioName} className="size-4 accent-primary" aria-label={selection.rowLabel(row)} checked={ticked} onChange={() => toggleRow(id, false)} />
    ) : (
      <Checkbox
        aria-label={selection.rowLabel(row)}
        checked={ticked}
        onClick={(event) => toggleRow(id, event.shiftKey)}
      />
    )
  }

  // ── Bodies: one per group ───────────────────────────────────────────────

  const totalCells = (subset: readonly Row[], groupKey?: string) => (
    <>
      {selection ? <TableCell /> : null}
      {detail ? <TableCell /> : null}
      {shown.map((column) => (
        <TableCell key={column.key} className={cn("font-medium", alignClass(column), column.hideBelow && HIDE_BELOW[column.hideBelow], column.className)}>
          {column.total?.(subset, groupKey)}
        </TableCell>
      ))}
    </>
  )

  const stateRow = (content: ReactNode, tone?: "error") => (
    <TableBody>
      <TableRow hover={false}>
        <TableCell colSpan={columnCount} className={cn("py-8 text-center text-muted-foreground", tone === "error" && "text-destructive")}>
          {content}
        </TableCell>
      </TableRow>
    </TableBody>
  )

  const groupHeading = (key: string, members: readonly Row[], folded: boolean) =>
    group?.collapsible ? (
      <button
        type="button"
        aria-expanded={!folded}
        onClick={() => setCollapsed(folded ? collapsed.filter((k) => k !== key) : [...collapsed, key])}
        className="inline-flex items-center gap-1.5 rounded-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
      >
        <ChevronRightIcon aria-hidden className={cn("size-3.5 transition-transform", !folded && "rotate-90")} />
        {group.header ? group.header(key, members) : key}
        <span className="text-xs font-normal text-muted-foreground tabular-nums">{members.length}</span>
      </button>
    ) : group?.header ? (
      group.header(key, members)
    ) : (
      key
    )

  const renderRow = (row: Row, sectionKey: string) => {
    const id = keyOf(row)
    const panel = detail ? detail(row) : null
    const hasPanel = panel !== null && panel !== undefined
    const open = hasPanel && expandedSet.has(id)
    const clickable = Boolean(onRowClick) || Boolean(props.onRowDoubleClick) || hasPanel
    const own = rowClassName?.(row)
    const base = clickable ? rowBase.clickable : rowBase.plain
    const canTick = selection ? (selection.selectable?.(row) ?? true) : false
    return (
      <DataRow<Row>
        key={`${sectionKey}\u0000${id}`}
        row={row}
        id={id}
        cells={cells}
        className={cn(base, open && "border-b-0", own)}
        selected={selectedSet.has(id)}
        active={activeRowKey === id}
        open={open}
        tabIndex={keyboard ? (tabKey === id ? 0 : -1) : undefined}
        clickable={clickable}
        box={!selection ? "none" : !canTick ? "blank" : single ? "radio" : "check"}
        boxLabel={canTick && selection ? selection.rowLabel(row) : ""}
        radioName={radioName}
        disclosure={detail ? (hasPanel ? 2 : 1) : 0}
        panel={open ? panel : null}
        columnCount={columnCount}
        cellClass={baseCell}
        api={api}
        stick={stick}
      />
    )
  }

  let bodies: ReactNode
  if (error) bodies = stateRow(error, "error")
  else if (loading && rows.length === 0) {
    bodies = (
      <TableBody aria-busy="true">
        {Array.from({ length: skeletonRows }, (_, i) => (
          <TableRow key={i} hover={false}>
            {selection ? <TableCell><Skeleton className="size-4 bg-(--fog-table-band)" /></TableCell> : null}
            {detail ? <TableCell /> : null}
            {shown.map((column) => (
              <TableCell key={column.key} className={cn(column.hideBelow && HIDE_BELOW[column.hideBelow], column.className)}>
                <Skeleton className={cn("h-4 bg-(--fog-table-band)", column.numeric ? "ml-auto w-12" : "w-3/4")} />
              </TableCell>
            ))}
          </TableRow>
        ))}
      </TableBody>
    )
  } else if (rows.length === 0) {
    bodies = stateRow(filtered ? (noMatch ?? "Nothing matches.") : (empty ?? "Nothing here yet."))
  } else if (virtual) {
    const Rows = boxed ? BoxRows : WindowRows
    bodies = (
      <TableBody>
        <Rows
          count={sorted.length}
          rowHeight={virtualOptions?.rowHeight ?? (density === "compact" ? 29 : 41)}
          overscan={virtualOptions?.overscan ?? 8}
          columnCount={columnCount}
          scrollBox={boxElement}
          onReady={(v) => {
            virtualizer.current = v
          }}
          draw={(index, measure) => {
            const row = sorted[index]!
            return React.cloneElement(renderRow(row, ""), { index, measureRef: measure })
          }}
        />
      </TableBody>
    )
  } else {
    const headerRow = (entry: LayoutEntry<Row>) => {
      const folded = collapsedSet.has(entry.key)
      const groupIds = selection && !single ? [...new Set(entry.rows.map(keyOf))].filter((id) => shownSet.has(id)) : []
      const figures = group?.cells?.(entry.key, entry.rows)
      const extra = group?.rowProps?.(entry.key, entry.rows)
      const indent = entry.depth ? { paddingLeft: `${1 + entry.depth * 1.25}rem` } : undefined
      return (
        <TableRow key={`h\u0000${entry.key}`} hover={false} data-depth={entry.depth || undefined} {...extra} className={cn("bg-(--fog-table-band)", extra?.className)}>
          {selection ? (
            <TableCell>
              {!single && groupIds.length ? (
                <Checkbox
                  aria-label={`Select every row in ${entry.key}`}
                  checked={selectionState(selection.selected, groupIds)}
                  onCheckedChange={(checked) => selection.onChange(withIds(selection.selected, groupIds, checked === true))}
                />
              ) : null}
            </TableCell>
          ) : null}
          {figures ? (
            <>
              {detail ? <TableCell /> : null}
              {shown.map((column, i) =>
                i === 0 ? (
                  <TableHead key={column.key} scope="rowgroup" style={indent} className={cn("text-sm text-foreground", column.className)}>
                    {groupHeading(entry.key, entry.rows, folded)}
                  </TableHead>
                ) : (
                  <TableCell key={column.key} className={cn("font-medium", alignClass(column), column.hideBelow && HIDE_BELOW[column.hideBelow], column.className)}>
                    {figures[column.key]}
                  </TableCell>
                ),
              )}
            </>
          ) : (
            <TableHead scope="rowgroup" colSpan={columnCount - (selection ? 1 : 0)} style={indent} className="text-sm text-foreground">
              {groupHeading(entry.key, entry.rows, folded)}
            </TableHead>
          )}
        </TableRow>
      )
    }
    // A <tbody> per top-level group (per group, when they don't nest).
    const sections: LayoutEntry<Row>[][] = []
    for (const entry of layout) {
      if (entry.type === "header" && entry.depth === 0) sections.push([])
      if (!sections.length) sections.push([])
      sections[sections.length - 1]!.push(entry)
    }
    bodies = sections.map((section) => (
      <TableBody key={section[0]!.key || "\u0000all"}>
        {section.map((entry) =>
          entry.type === "header" ? (
            group ? headerRow(entry) : null
          ) : entry.type === "rows" ? (
            entry.rows.map((row) => renderRow(row, entry.key))
          ) : group?.totals && hasTotals ? (
            <TableRow key={`t\u0000${entry.key}`} hover={false} data-total="group" data-depth={entry.depth || undefined}>
              {totalCells(entry.rows, entry.key)}
            </TableRow>
          ) : null,
        )}
      </TableBody>
    ))
  }

  // ── Cards, on a narrow box ──────────────────────────────────────────────

  if (asCards && card) {
    return (
      <div ref={boxRef} data-slot="data-table" className={cn("@container", className)}>
        {error || (loading && rows.length === 0) || rows.length === 0 ? (
          <div className={cn("px-4 py-8 text-center text-sm text-muted-foreground", error && "text-destructive")}>
            {error ?? (loading ? "Loading…" : filtered ? (noMatch ?? "Nothing matches.") : (empty ?? "Nothing here yet."))}
          </div>
        ) : (
          <ul aria-label={caption} className="divide-y divide-border">
            {selectAll ? (
              <li className="flex items-center gap-3 px-4 py-2 text-xs text-muted-foreground">
                {selectAll}
                <span>{shownIds.length} shown</span>
              </li>
            ) : null}
            {groups.map((section) => (
              <Fragment key={section.key || "\u0000all"}>
                {group ? <li className="bg-(--fog-table-band) px-4 py-2 text-sm font-medium">{group.header ? group.header(section.key, section.rows) : section.key}</li> : null}
                {section.rows.map((row) => {
                  const id = keyOf(row)
                  return (
                    <li
                      key={`${section.key}\u0000${id}`}
                      data-row-key={id}
                      onClick={onRowClick ? (event) => !ownClick(event) && onRowClick(row, event) : undefined}
                      className={cn(
                        "flex items-start gap-3 px-4 py-3",
                        onRowClick && "cursor-pointer hover:bg-(--fog-table-hover)",
                        selectedSet.has(id) && "bg-(--fog-table-selected)",
                        activeRowKey === id && "bg-(--fog-table-active)",
                        rowClassName?.(row),
                      )}
                    >
                      {selection ? <div className="pt-0.5">{cardBox(row, id)}</div> : null}
                      <div className="min-w-0 flex-1">{card(row)}</div>
                    </li>
                  )
                })}
              </Fragment>
            ))}
          </ul>
        )}
      </div>
    )
  }

  const sticky = stickyHeader || boxed
  return (
    <div
      ref={boxRef}
      data-slot="data-table"
      aria-busy={props.refreshing ? "true" : undefined}
      className={cn("relative @container", boxed && "overflow-auto", className)}
      style={boxed ? { maxHeight: virtualOptions?.maxHeight } : undefined}
    >
      {props.refreshing ? (
        <>
          <div aria-hidden data-slot="table-refreshing" className="pointer-events-none absolute inset-x-0 top-0 z-30 h-0.5 overflow-hidden">
            <div className="h-full w-1/3 animate-[fog-table-refresh_1.1s_ease-in-out_infinite] bg-primary" />
          </div>
          <span role="status" className="sr-only">
            Updating…
          </span>
        </>
      ) : null}
      <Table
        density={density}
        inset={inset}
        fixed={fixed}
        scroll={scroll && !sticky}
        className={tableClassName}
        onKeyDown={keyboard ? rowsKeyDown : undefined}
        aria-rowcount={virtual ? sorted.length + 1 : undefined}
      >
        <TableCaption className="sr-only">{caption}</TableCaption>
        <TableHeader className={props.headerRow === false ? "sr-only" : undefined}>
          <TableRow hover={false}>
            {selection ? (
              <TableHead scope="col" data-sticky={stick ? "" : undefined} style={stick ? { left: stick.box } : undefined} className={cn("w-10", sticky && STICKY, stick && STUCK_HEAD)}>
                {selectAll ?? <span className="sr-only">Select</span>}
              </TableHead>
            ) : null}
            {detail ? (
              <TableHead scope="col" data-sticky={stick ? "" : undefined} style={stick ? { left: stick.disclose } : undefined} className={cn("w-8 !px-1", sticky && STICKY, stick && STUCK_HEAD)}>
                {openable.length > 1 ? (
                  <button
                    type="button"
                    aria-label={allOpen ? "Hide every row's details" : "Show every row's details"}
                    aria-expanded={allOpen}
                    onClick={() => setExpanded(allOpen ? [] : openable)}
                    className="grid size-6 place-items-center rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
                  >
                    <ChevronsUpDownIcon aria-hidden className="size-3.5" />
                  </button>
                ) : (
                  <span className="sr-only">Details</span>
                )}
              </TableHead>
            ) : null}
            {shown.map((column, columnIndex) => {
              const active = sort?.key === column.key
              const sortable = isSortable(column)
              const right = (column.align ?? (column.numeric ? "right" : undefined)) === "right"
              return (
                <TableHead
                  key={column.key}
                  scope="col"
                  aria-sort={sortable ? (active ? (sort.direction === "asc" ? "ascending" : "descending") : "none") : undefined}
                  data-sticky={stick && columnIndex === 0 ? "" : undefined}
                  style={stick && columnIndex === 0 ? { left: stick.first } : undefined}
                  className={cn(
                    props.columnMenu && "group/head",
                    alignClass(column),
                    column.hideBelow && HIDE_BELOW[column.hideBelow],
                    sticky && STICKY,
                    stick && columnIndex === 0 && STUCK_HEAD,
                    column.className,
                    column.headerClassName,
                  )}
                >
                  {column.srHeader ? <span className="sr-only">{column.srHeader}</span> : null}
                  <span className={cn("inline-flex items-center gap-0.5", right && "flex-row-reverse")}>
                  {sortable ? (
                    <button
                      type="button"
                      onClick={() => setSort(nextSort(sort, column.key, { firstDirection: column.firstDirection, clearable: props.sortClearable }))}
                      className={cn(
                        "inline-flex items-center gap-1 rounded-sm outline-none transition-colors [font:inherit] [letter-spacing:inherit] [text-transform:inherit] hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50",
                        right && "flex-row-reverse",
                        active && "text-foreground",
                      )}
                    >
                      {column.header}
                      {sortIcon(column)}
                    </button>
                  ) : (
                    column.header
                  )}
                  {headerMenu(column, right)}
                  </span>
                </TableHead>
              )
            })}
          </TableRow>
        </TableHeader>
        {bodies}
        {totals && hasTotals && rows.length > 0 && !error ? (
          <TableFooter>
            <TableRow hover={false} data-total="table">
              {totalCells(sorted)}
            </TableRow>
          </TableFooter>
        ) : null}
      </Table>
    </div>
  )
}

const STICKY = "sticky top-[var(--fog-table-top,0px)] z-10 bg-[var(--fog-table-head,var(--color-background))]"
// A lead header cell that also sticks left sits over both the rows and the other headers.
const STUCK_HEAD = "sticky z-20 shadow-[inset_-1px_0_0_var(--color-border)]"

export type { SortDirection, SortState }
