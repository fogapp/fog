// fog's table engine: what a table does to its rows (sort, search, facet
// filters, groups, totals' rows, selection, pages), as pure functions with
// no React and no markup, so every app's tables order, filter and select
// the same way, and a page can run the same steps for an export.
//
// It brings together what the apps had each grown on their own: clerk's
// sort (stable, nulls last, numbers inside strings read as numbers), aio's
// facets (a column's discrete values, which both filter and group), and
// fin's pages (a page that a filter emptied falls back to the last one).
//
// fog-data-table renders a table from these; fog-table-toolbar draws the
// search, the facet menus and the pager over them.

export type SortDirection = "asc" | "desc"

export interface SortState {
  key: string
  direction: SortDirection
}

/**
 * `null` means absent, not smallest: it sinks to the bottom whichever way the
 * column points. A source that has never been fetched must not lead the
 * "oldest fetch first" view, because it has no fetch to be old.
 */
export type SortValue = string | number | boolean | Date | null | undefined

/** The part of a column the engine reads. fog-data-table's Column extends it. */
export interface EngineColumn<Row> {
  key: string
  /** Supplying this makes the column sortable here, in the browser. */
  sortValue?: (row: Row) => SortValue
  /**
   * The rows arrive in this column's order from somewhere else (the server, a
   * query): the header still sorts, but the engine leaves the order alone.
   */
  sortable?: boolean
  /** Which way a first click points. Numbers and times usually want "desc", biggest or newest first. */
  firstDirection?: SortDirection
  /** One value or several (tags). None at all reads as NONE, so a row never vanishes from its own filter. */
  facet?: (row: Row) => string | readonly string[] | null | undefined
  /** The order facet values are listed and grouped in, when alphabetical is wrong. */
  facetOrder?: readonly string[]
  /** What the column puts in an export (CSV). Default: its sortValue. */
  exportValue?: (row: Row) => SortValue
  /** Leave the column out of exports (an actions column). Default: in, when it has a value. */
  exportable?: boolean
}

/** The facet value of a row that has none. */
export const NONE = "(none)"

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" })

/** Whether a header can be clicked to sort, in the browser or by whoever supplies the rows. */
export function isSortable<Row>(column: EngineColumn<Row>): boolean {
  return Boolean(column.sortValue) || Boolean(column.sortable)
}

export interface NextSortOptions {
  /** Which way a new column starts. Default "asc". */
  firstDirection?: SortDirection
  /** A third click returns to the order the rows arrived in. Default false: it flips back. */
  clearable?: boolean
}

/**
 * Clicking a new column starts it its first way; clicking the current one
 * flips it, and with `clearable` a third click clears the sort.
 */
export function nextSort(current: SortState | null | undefined, key: string, options: NextSortOptions = {}): SortState | null {
  const first = options.firstDirection ?? "asc"
  if (current?.key !== key) return { key, direction: first }
  if (current.direction === first) return { key, direction: first === "asc" ? "desc" : "asc" }
  return options.clearable ? null : { key, direction: first }
}

function compareValues(a: Exclude<SortValue, null | undefined>, b: Exclude<SortValue, null | undefined>): number {
  if (typeof a === "string" && typeof b === "string") return collator.compare(a, b)
  const x = a instanceof Date ? a.getTime() : Number(a)
  const y = b instanceof Date ? b.getTime() : Number(b)
  if (Number.isNaN(x) || Number.isNaN(y)) return collator.compare(String(a), String(b))
  return x - y
}

/**
 * The rows in `sort`'s order. A column with no `sortValue` (a server-sorted
 * one, or no sort at all) leaves them as they came. Array#sort is stable, so
 * rows that tie keep the order they arrived in, which is usually the server's
 * own tiebreak, in both directions.
 */
export function sortRows<Row>(rows: readonly Row[], columns: readonly EngineColumn<Row>[], sort: SortState | null | undefined): Row[] {
  const value = sort ? columns.find((c) => c.key === sort.key)?.sortValue : undefined
  if (!sort || !value) return [...rows]
  const sign = sort.direction === "asc" ? 1 : -1
  // Each row's value once, not once per comparison: a sortValue that builds
  // a Date would otherwise run 2·n·log n times.
  const keyed = rows.map((row, index) => ({ row, index, value: value(row) }))
  keyed.sort((a, b) => {
    const leftAbsent = a.value === null || a.value === undefined
    const rightAbsent = b.value === null || b.value === undefined
    if (leftAbsent || rightAbsent) return leftAbsent === rightAbsent ? a.index - b.index : leftAbsent ? 1 : -1
    return compareValues(a.value!, b.value!) * sign || a.index - b.index
  })
  return keyed.map((k) => k.row)
}

/** A row's values for a faceted column, never empty. */
export function facetValues<Row>(column: EngineColumn<Row>, row: Row): string[] {
  const value = column.facet?.(row)
  const list = (typeof value === "string" ? [value] : value ? [...value] : []).filter((v) => v !== "")
  return list.length ? list : [NONE]
}

/** Every word of the query has to appear somewhere in the row's text, in any order, any case. */
export function matchesSearch(text: string, query: string): boolean {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.length) return true
  const hay = text.toLowerCase()
  return words.every((w) => hay.includes(w))
}

/** Column key to the values ticked for it. A column with nothing ticked does not filter. */
export type Filters = Readonly<Record<string, readonly string[]>>

/** Within a column the ticked values are alternatives; across columns every filter has to hold. */
export function matchesFilters<Row>(row: Row, columns: readonly EngineColumn<Row>[], filters: Filters, except?: string): boolean {
  for (const column of columns) {
    const want = filters[column.key]
    if (!want?.length || column.key === except || !column.facet) continue
    const have = facetValues(column, row)
    if (!want.some((w) => have.includes(w))) return false
  }
  return true
}

/** A column's filter with one value toggled. An emptied column drops out, so "no filters" is `{}`. */
export function toggleFilter(filters: Filters, column: string, value: string): Filters {
  const current = filters[column] ?? []
  const next = current.includes(value) ? current.filter((v) => v !== value) : [...current, value]
  const rest = Object.fromEntries(Object.entries(filters).filter(([key]) => key !== column))
  return next.length ? { ...rest, [column]: next } : rest
}

/** Whether any column filters at all. */
export function hasFilters(filters: Filters): boolean {
  return Object.values(filters).some((values) => values.length > 0)
}

/** Facet values in the column's order: `facetOrder` first, then alphabetical, NONE last. */
export function compareFacets(order?: readonly string[]): (a: string, b: string) => number {
  return (a, b) => {
    if (a === NONE || b === NONE) return a === b ? 0 : a === NONE ? 1 : -1
    const ia = order?.indexOf(a) ?? -1
    const ib = order?.indexOf(b) ?? -1
    if (ia >= 0 || ib >= 0) return ia < 0 ? 1 : ib < 0 ? -1 : ia - ib
    return collator.compare(a, b)
  }
}

export interface FacetCount {
  value: string
  count: number
}

/**
 * The values a column's filter offers, each with how many rows it would
 * show. Counts respect the search and every *other* column's filter, not the
 * column's own: ticking "read" must not make "destructive" read as zero.
 * Every value in the data is offered, even at zero, so the menu doesn't
 * reshuffle as other filters change.
 */
export function facetCounts<Row>(options: {
  rows: readonly Row[]
  columns: readonly EngineColumn<Row>[]
  column: string
  filters: Filters
  query?: string
  searchText?: (row: Row) => string
}): FacetCount[] {
  const column = options.columns.find((c) => c.key === options.column)
  if (!column?.facet) return []
  const counts = new Map<string, number>()
  for (const row of options.rows) for (const v of facetValues(column, row)) counts.set(v, counts.get(v) ?? 0)
  for (const row of options.rows) {
    if (options.query && options.searchText && !matchesSearch(options.searchText(row), options.query)) continue
    if (!matchesFilters(row, options.columns, options.filters, column.key)) continue
    for (const v of facetValues(column, row)) counts.set(v, (counts.get(v) ?? 0) + 1)
  }
  const order = compareFacets(column.facetOrder)
  return [...counts].map(([value, count]) => ({ value, count })).sort((a, b) => order(a.value, b.value))
}

/** The rows that pass the search and every filter, in the order they came. */
export function filterRows<Row>(
  rows: readonly Row[],
  options: { columns: readonly EngineColumn<Row>[]; filters?: Filters; query?: string; searchText?: (row: Row) => string },
): Row[] {
  const { columns, filters = {}, query = "", searchText } = options
  const searching = Boolean(query.trim() && searchText)
  if (!searching && !hasFilters(filters)) return [...rows]
  return rows.filter((row) => (!searching || matchesSearch(searchText!(row), query)) && matchesFilters(row, columns, filters))
}

export interface RowGroup<Row> {
  key: string
  rows: Row[]
}

/**
 * Partitions rows into groups, each keeping its rows in the order they came.
 * Without `order` the groups come in order of first appearance, so a table
 * sorted newest first also puts the group with the newest row first. A row
 * may belong to several groups (`of` returns a list) and is then listed
 * under each.
 */
export function groupRows<Row>(
  rows: readonly Row[],
  of: (row: Row) => string | readonly string[],
  order?: (a: string, b: string) => number,
): RowGroup<Row>[] {
  const buckets = new Map<string, Row[]>()
  for (const row of rows) {
    const keys = of(row)
    for (const key of typeof keys === "string" ? [keys] : keys.length ? keys : [NONE]) {
      const bucket = buckets.get(key)
      if (bucket) bucket.push(row)
      else buckets.set(key, [row])
    }
  }
  const groups = [...buckets].map(([key, members]) => ({ key, rows: members }))
  return order ? groups.sort((a, b) => order(a.key, b.key)) : groups
}

// ── Selection ────────────────────────────────────────────────────────────
//
// Selections are ids (a table's rowKey). A selection only ever holds rows on
// show: a bulk action must never reach a row a filter is hiding.

/** The ids in `selected` that are among `shown`, in `selected`'s order. */
export function selectedAmong(selected: readonly string[], shown: readonly string[]): string[] {
  const visible = new Set(shown)
  return selected.filter((id) => visible.has(id))
}

/** Add or remove a set of ids as one: the header's checkbox, a group's, a shift-click. */
export function withIds(selected: readonly string[], ids: readonly string[], on: boolean): string[] {
  if (on) {
    const have = new Set(selected)
    return [...selected, ...ids.filter((id, i) => !have.has(id) && ids.indexOf(id) === i)]
  }
  const drop = new Set(ids)
  return selected.filter((id) => !drop.has(id))
}

/** `selected` with one id toggled. */
export function toggleId(selected: readonly string[], id: string): string[] {
  return selected.includes(id) ? selected.filter((each) => each !== id) : [...selected, id]
}

/** The ids from one to the other, both included, either way round: what a shift-click covers. */
export function rangeIds(order: readonly string[], from: string, to: string): string[] {
  const a = order.indexOf(from)
  const b = order.indexOf(to)
  if (b < 0) return []
  if (a < 0) return [to]
  return order.slice(Math.min(a, b), Math.max(a, b) + 1)
}

/** What a select-all box shows for the rows on show. */
export function selectionState(selected: readonly string[], shown: readonly string[]): boolean | "indeterminate" {
  if (!shown.length) return false
  const have = new Set(selected)
  const count = shown.filter((id) => have.has(id)).length
  return count === 0 ? false : count === shown.length ? true : "indeterminate"
}

// ── Pages ────────────────────────────────────────────────────────────────

export interface PageInfo {
  /** Zero-based, and always a page that exists, even after a filter emptied the one asked for. */
  page: number
  pageCount: number
  /** Zero-based index of the first row on the page, and one past the last. */
  start: number
  end: number
  total: number
}

export function pageInfo(total: number, page: number, pageSize: number): PageInfo {
  const size = Math.max(1, Math.floor(pageSize))
  const pageCount = Math.max(1, Math.ceil(total / size))
  const clamped = Math.min(Math.max(0, Math.floor(page)), pageCount - 1)
  const start = clamped * size
  return { page: clamped, pageCount, start, end: Math.min(total, start + size), total }
}

/** The rows on one page (see pageInfo for how the page is kept in range). */
export function pageRows<Row>(rows: readonly Row[], page: number, pageSize: number): Row[] {
  const info = pageInfo(rows.length, page, pageSize)
  return rows.slice(info.start, info.end)
}

/** A column's name in a menu: its label, else its header when that's text, else its key. */
export function columnLabel(column: { key: string; label?: string; header?: unknown; srHeader?: string }): string {
  return column.label ?? (typeof column.header === "string" && column.header ? column.header : (column.srHeader ?? column.key))
}

// ── Export ───────────────────────────────────────────────────────────────

function csvField(value: SortValue): string {
  if (value === null || value === undefined) return ""
  const text = value instanceof Date ? value.toISOString() : typeof value === "boolean" ? (value ? "true" : "false") : String(value)
  // Quote what would break a field, and anything a spreadsheet would run as a formula.
  const safe = /^[=+\-@\t\r]/.test(text) && typeof value === "string" ? `'${text}` : text
  return /[",\r\n]/.test(safe) || safe !== text ? `"${safe.replace(/"/g, '""')}"` : safe
}

/**
 * The rows as CSV, one column per column that has an exportValue or a
 * sortValue (and isn't `exportable: false`), headed by its label. Give it
 * the rows in the order on screen (sortRows) to export what's shown.
 */
export function toCsv<Row>(
  columns: readonly (EngineColumn<Row> & { label?: string; header?: unknown; srHeader?: string })[],
  rows: readonly Row[],
): string {
  const out = columns.filter((c) => c.exportable !== false && (c.exportValue || c.sortValue))
  const lines = [out.map((c) => csvField(columnLabel(c))).join(",")]
  for (const row of rows) lines.push(out.map((c) => csvField((c.exportValue ?? c.sortValue)!(row))).join(","))
  return lines.join("\r\n") + "\r\n"
}

/** Hands `csv` to the browser as a file to save. (The one function here that touches the page.) */
export function downloadCsv(filename: string, csv: string): void {
  // A byte-order mark, so a spreadsheet reads the file as UTF-8.
  const blob = new Blob(["\ufeff", csv], { type: "text/csv;charset=utf-8" })
  const url = URL.createObjectURL(blob)
  const link = document.createElement("a")
  link.href = url
  link.download = filename.endsWith(".csv") ? filename : `${filename}.csv`
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

// ── Conditions ───────────────────────────────────────────────────────────
//
// The filter bar's filters: a field, an operator and a value, any number of
// them, all or any of which must hold. The operator names are fin's (its
// server and saved views speak them), so a condition can go to a server as
// it is, or be applied here to rows already in the browser.

export type ConditionOperator =
  | "equals"
  | "not_equals"
  | "contains"
  | "greater_than"
  | "less_than"
  | "month"
  | "gte"
  | "lte"
  | "blank"
  | "present"

export interface Condition {
  /** Tells conditions on the same field apart while they're edited. */
  id: number
  field: string
  operator: ConditionOperator
  /** As typed or chosen: text, a number, an ISO date or month, a choice's value. Empty for blank / present. */
  value: string
}

/** How a field is filtered, which decides its operators and its editor. */
export type FieldKind = "text" | "number" | "date" | "choice"

export interface ConditionField<Row> {
  key: string
  label: string
  kind: FieldKind
  /**
   * The row's value, for filtering in the browser: text, a number, an ISO
   * date (or a Date), or a choice's value (several for tags). Without it,
   * conditions on the field are the server's to apply and pass every row here.
   */
  value?: (row: Row) => SortValue | readonly string[]
  /** A choice field's values, in order. */
  options?: readonly { value: string; label: string }[]
  /** The operator a new condition starts with. Default: the kind's first. */
  defaultOperator?: ConditionOperator
  /** Placeholder for a text field's box. */
  placeholder?: string
}

/** The operators each kind offers, first the default. */
export const OPERATORS: Readonly<Record<FieldKind, readonly ConditionOperator[]>> = {
  text: ["contains", "equals", "not_equals", "blank", "present"],
  number: ["greater_than", "equals", "less_than", "blank", "present"],
  date: ["month", "gte", "lte", "blank", "present"],
  choice: ["equals", "not_equals", "blank", "present"],
}

/** How an operator reads in a filter pill. */
export const OPERATOR_LABELS: Readonly<Record<ConditionOperator, string>> = {
  equals: "is",
  not_equals: "is not",
  contains: "contains",
  greater_than: ">",
  less_than: "<",
  month: "in",
  gte: "on or after",
  lte: "on or before",
  blank: "is empty",
  present: "is set",
}

/** Operators that take no value. */
export function needsValue(operator: ConditionOperator): boolean {
  return operator !== "blank" && operator !== "present"
}

function isoDay(value: SortValue | readonly string[]): string {
  if (value instanceof Date) return value.toISOString().slice(0, 10)
  return typeof value === "string" ? value.slice(0, 10) : ""
}

/** Does one condition hold for one row? A field with no `value` holds for every row. */
export function matchesCondition<Row>(row: Row, field: ConditionField<Row> | undefined, condition: Condition): boolean {
  if (!field?.value) return true
  const raw = field.value(row)
  const empty = raw === null || raw === undefined || raw === "" || (Array.isArray(raw) && raw.length === 0)
  if (condition.operator === "blank") return empty
  if (condition.operator === "present") return !empty
  if (empty) return condition.operator === "not_equals"
  const want = condition.value
  switch (field.kind) {
    case "number": {
      const have = raw instanceof Date ? raw.getTime() : Number(raw)
      const n = Number(want)
      if (Number.isNaN(have) || Number.isNaN(n)) return false
      if (condition.operator === "greater_than") return have > n
      if (condition.operator === "less_than") return have < n
      if (condition.operator === "not_equals") return have !== n
      return have === n
    }
    case "date": {
      const day = isoDay(raw)
      if (condition.operator === "month") return day.startsWith(want)
      if (condition.operator === "gte") return day >= want
      if (condition.operator === "lte") return day <= want
      if (condition.operator === "not_equals") return day !== want
      return day === want
    }
    case "choice": {
      const values = Array.isArray(raw) ? raw : [String(raw)]
      return condition.operator === "not_equals" ? !values.includes(want) : values.includes(want)
    }
    default: {
      const text = String(raw).toLowerCase()
      const needle = want.toLowerCase()
      if (condition.operator === "contains") return text.includes(needle)
      if (condition.operator === "not_equals") return text !== needle
      return text === needle
    }
  }
}

/** The rows the conditions let through: all of them must hold, or (matchAll false) any one. */
export function applyConditions<Row>(
  rows: readonly Row[],
  fields: readonly ConditionField<Row>[],
  conditions: readonly Condition[],
  matchAll = true,
): Row[] {
  const live = conditions.filter((c) => !needsValue(c.operator) || c.value !== "")
  if (!live.length) return [...rows]
  const byKey = new Map(fields.map((f) => [f.key, f]))
  return rows.filter((row) => {
    const hits = live.map((c) => matchesCondition(row, byKey.get(c.field), c))
    return matchAll ? hits.every(Boolean) : hits.some(Boolean)
  })
}

let nextConditionId = 1

/** A new condition on a field, with the field's default operator. */
export function newCondition<Row>(field: ConditionField<Row>, operator?: ConditionOperator, value = ""): Condition {
  return { id: nextConditionId++, field: field.key, operator: operator ?? field.defaultOperator ?? OPERATORS[field.kind][0]!, value }
}
