// The state behind a fog table, as hooks: a selection that only holds rows on
// show, a search and facet filters over rows already in the browser, and a
// page. Each takes its value and setter from the caller when given them (a
// URL, a parent) and keeps its own otherwise.
import { useCallback, useDeferredValue, useMemo, useState } from "react"
import {
  facetCounts,
  filterRows,
  hasFilters,
  pageInfo,
  selectedAmong,
  toggleFilter,
  type EngineColumn,
  type FacetCount,
  type Filters,
  type PageInfo,
} from "@/fog-ui/fog/table-engine"

/** A value the caller can own (`value` and `onChange`), or leave to the hook (`initial`). */
export function useControllable<T>(value: T | undefined, initial: T, onChange?: (next: T) => void): [T, (next: T) => void] {
  const [own, setOwn] = useState(initial)
  const controlled = value !== undefined
  const current = controlled ? value : own
  const set = useCallback(
    (next: T) => {
      if (!controlled) setOwn(next)
      onChange?.(next)
    },
    [controlled, onChange],
  )
  return [current, set]
}

export interface RowSelection {
  /** The ticked ids among the rows on show, which is all a bulk action may touch. */
  selected: string[]
  onChange: (ids: string[]) => void
  clear: () => void
}

/**
 * A selection over the rows on show. A row that leaves them (a filter, a
 * refetch that resolved it) leaves the selection too, and stays out when it
 * comes back, so nothing is acted on from behind a filter.
 */
export function useRowSelection(shownIds: readonly string[]): RowSelection {
  const shownKey = shownIds.join("\u0000")
  const [state, setState] = useState<{ picked: string[]; shownKey: string }>({ picked: [], shownKey })
  let picked = state.picked
  if (state.shownKey !== shownKey) {
    // Adjusting state while rendering, as React documents for "state from
    // props": the pruned selection is what this render and the next use.
    picked = selectedAmong(state.picked, shownIds)
    setState({ picked, shownKey })
  }
  const selected = useMemo(() => selectedAmong(picked, shownIds), [picked, shownIds])
  const onChange = useCallback((ids: string[]) => setState((s) => ({ ...s, picked: ids })), [])
  const clear = useCallback(() => setState((s) => ({ ...s, picked: [] })), [])
  return { selected, onChange, clear }
}

export interface TableFilterOptions<Row> {
  rows: readonly Row[]
  columns: readonly EngineColumn<Row>[]
  /** The text a search looks in. Without it there is no search. */
  searchText?: (row: Row) => string
  query?: string
  onQueryChange?: (query: string) => void
  filters?: Filters
  onFiltersChange?: (filters: Filters) => void
}

export interface TableFilter<Row> {
  /** The rows that match, in the order they came (the table sorts them). */
  rows: Row[]
  query: string
  setQuery: (query: string) => void
  filters: Filters
  setFilters: (filters: Filters) => void
  toggle: (column: string, value: string) => void
  /** Clear the search and every filter. */
  clear: () => void
  /** Each value of a faceted column, with how many rows it would show. */
  facets: (column: string) => FacetCount[]
  /** All the rows, and how many match. */
  total: number
  matched: number
  /** Whether a search or filter is narrowing the rows: an empty table then means "no match", not "none". */
  filtered: boolean
}

/**
 * Search and facet filters over rows already in the browser. The search is
 * deferred, so typing stays quick over a long table: the field updates at
 * once and the rows catch up.
 */
export function useTableFilter<Row>(options: TableFilterOptions<Row>): TableFilter<Row> {
  const { rows, columns, searchText } = options
  const [query, setQuery] = useControllable(options.query, "", options.onQueryChange)
  const [filters, setFilters] = useControllable<Filters>(options.filters, {}, options.onFiltersChange)
  const deferred = useDeferredValue(query)
  // Each row's search text once per `rows`, not once per keystroke.
  const texts = useMemo(() => {
    if (!searchText) return undefined
    const byRow = new Map<Row, string>()
    for (const row of rows) byRow.set(row, searchText(row).toLowerCase())
    return (row: Row) => byRow.get(row) ?? searchText(row).toLowerCase()
  }, [rows, searchText])
  const matched = useMemo(() => filterRows(rows, { columns, filters, query: deferred, searchText: texts }), [rows, columns, filters, deferred, texts])
  const toggle = useCallback((column: string, value: string) => setFilters(toggleFilter(filters, column, value)), [filters, setFilters])
  const clear = useCallback(() => {
    setQuery("")
    setFilters({})
  }, [setQuery, setFilters])
  // Every faceted column counted once per change of rows, filters or search,
  // however often the toolbar asks.
  const counts = useMemo(() => {
    const byColumn = new Map<string, FacetCount[]>()
    for (const column of columns) {
      if (column.facet) byColumn.set(column.key, facetCounts({ rows, columns, column: column.key, filters, query: deferred, searchText: texts }))
    }
    return byColumn
  }, [rows, columns, filters, deferred, texts])
  const facets = useCallback((column: string) => counts.get(column) ?? [], [counts])
  return {
    rows: matched,
    query,
    setQuery,
    filters,
    setFilters,
    toggle,
    clear,
    facets,
    total: rows.length,
    matched: matched.length,
    filtered: Boolean(query.trim() && searchText) || hasFilters(filters),
  }
}

export interface Pagination extends PageInfo {
  pageSize: number
  setPage: (page: number) => void
}

/**
 * A page over `total` rows. The page is always one that exists: a filter
 * that shrinks the rows to two pages moves page 5 to page 2, not to nothing.
 */
export function usePagination(total: number, pageSize: number, options: { page?: number; onPageChange?: (page: number) => void } = {}): Pagination {
  const [page, setPage] = useControllable(options.page, 0, options.onPageChange)
  return { ...pageInfo(total, page, pageSize), pageSize, setPage }
}

export interface ColumnPrefs {
  /** Keys of the hidden columns: hand to DataTable's hiddenColumns. */
  hidden: readonly string[]
  setHidden: (keys: readonly string[]) => void
  /** Back to the table's own default. */
  reset: () => void
}

function readStored(key: string): readonly string[] | null {
  try {
    const raw = window.localStorage.getItem(key)
    const parsed: unknown = raw ? JSON.parse(raw) : null
    return Array.isArray(parsed) && parsed.every((k) => typeof k === "string") ? parsed : null
  } catch {
    return null
  }
}

/**
 * Which columns a person has hidden, remembered in this browser under
 * `storageKey` (one per table: "fin.transactions.columns"). Storage that
 * can't be read or written (a private window) just isn't remembered.
 */
export function useColumnPrefs(storageKey: string, options: { defaultHidden?: readonly string[] } = {}): ColumnPrefs {
  const fallbackKey = (options.defaultHidden ?? []).join("\u0000")
  const fallback = useMemo<readonly string[]>(() => (fallbackKey ? fallbackKey.split("\u0000") : []), [fallbackKey])
  const [hidden, setOwn] = useState<readonly string[]>(() => (typeof window === "undefined" ? fallback : (readStored(storageKey) ?? fallback)))
  const setHidden = useCallback(
    (keys: readonly string[]) => {
      setOwn(keys)
      try {
        window.localStorage.setItem(storageKey, JSON.stringify(keys))
      } catch {
        /* not remembered */
      }
    },
    [storageKey],
  )
  const reset = useCallback(() => {
    setOwn(fallback)
    try {
      window.localStorage.removeItem(storageKey)
    } catch {
      /* nothing to forget */
    }
  }, [storageKey, fallback])
  return { hidden, setHidden, reset }
}

export interface AllMatching {
  /** Every row that matches is selected, past the ones on show (a server query does the work). */
  all: boolean
  /** Every row on show is ticked and there are more: offer "Select all N matching". */
  offer: boolean
  selectAll: () => void
  reset: () => void
}

/**
 * "Select all 1,204 matching" over a paged or limited table: once every row
 * on show is ticked, the page can widen the selection to everything that
 * matches. It holds only while every row on show stays ticked, so unticking
 * one narrows it back. The page decides what "all" means when it acts (send
 * the query rather than ids); this only keeps the state.
 */
export function useAllMatching(selectedCount: number, shownCount: number, total: number): AllMatching {
  const [chosen, setChosen] = useState(false)
  const pageFull = shownCount > 0 && selectedCount >= shownCount
  // Unticking a row lets go of "all", for good: ticking it again ticks the page.
  if (chosen && !pageFull) setChosen(false)
  const all = chosen && pageFull && total > shownCount
  const selectAll = useCallback(() => setChosen(true), [])
  const reset = useCallback(() => setChosen(false), [])
  return { all, offer: pageFull && total > shownCount && !all, selectAll, reset }
}
