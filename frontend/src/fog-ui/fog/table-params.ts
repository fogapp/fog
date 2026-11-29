// A table's state in the URL: sort, search, filters and page, read from and
// written to URLSearchParams. Router-free on purpose: each app hands these
// its own router's search params (react-router's useSearchParams, a hash,
// window.location), so a table's view survives a reload and can be linked.
//
//   ?sort=amount&dir=desc&q=rent&f.status=open&f.status=late&page=2
//
// Pages are 1-based in the URL and 0-based in code. Anything at its default
// is left out, so an untouched table has a clean URL.
import type { Filters, SortDirection, SortState } from "@/fog-ui/fog/table-engine"

export interface TableParams {
  sort: SortState | null
  query: string
  filters: Filters
  page: number
}

export interface TableParamsOptions {
  /** Put in front of every name, for two tables on one page ("tx." → tx.sort). */
  prefix?: string
  /** The sort when the URL names none (and so the one left out of it). */
  defaultSort?: SortState | null
  /** Only these sort keys are read from the URL; anything else falls back. */
  sortKeys?: readonly string[]
  /** Only these columns' filters are read. Default: every f.* name. */
  filterKeys?: readonly string[]
}

function names(prefix = "") {
  return { sort: `${prefix}sort`, dir: `${prefix}dir`, q: `${prefix}q`, page: `${prefix}page`, filter: `${prefix}f.` }
}

export function readTableParams(params: URLSearchParams, options: TableParamsOptions = {}): TableParams {
  const n = names(options.prefix)
  const fallback = options.defaultSort ?? null
  const key = params.get(n.sort)
  const dir = params.get(n.dir)
  let sort = fallback
  if (key === "" && fallback) sort = null
  else if (key && (!options.sortKeys || options.sortKeys.includes(key))) {
    const direction: SortDirection = dir === "asc" || dir === "desc" ? dir : (fallback?.key === key ? fallback.direction : "asc")
    sort = { key, direction }
  }
  const filters: Record<string, string[]> = {}
  for (const [name, value] of params) {
    if (!name.startsWith(n.filter) || !value) continue
    const column = name.slice(n.filter.length)
    if (options.filterKeys && !options.filterKeys.includes(column)) continue
    const list = (filters[column] ??= [])
    if (!list.includes(value)) list.push(value)
  }
  const page = Number.parseInt(params.get(n.page) ?? "", 10)
  return { sort, query: params.get(n.q) ?? "", filters, page: Number.isFinite(page) && page > 1 ? page - 1 : 0 }
}

/**
 * `params` with the table's state written over it. Other names in it are
 * kept; the table's own are replaced, and left out where at their default.
 */
export function writeTableParams(params: URLSearchParams, state: Partial<TableParams>, options: TableParamsOptions = {}): URLSearchParams {
  const n = names(options.prefix)
  const next = new URLSearchParams(params)
  if ("sort" in state) {
    next.delete(n.sort)
    next.delete(n.dir)
    const sort = state.sort
    const fallback = options.defaultSort ?? null
    const isDefault = sort?.key === fallback?.key && sort?.direction === fallback?.direction
    if (sort && !isDefault) {
      next.set(n.sort, sort.key)
      next.set(n.dir, sort.direction)
    } else if (!sort && fallback) {
      // No sort when the table has a default one: say so, or the default comes back.
      next.set(n.sort, "")
    }
  }
  if ("query" in state) {
    if (state.query?.trim()) next.set(n.q, state.query)
    else next.delete(n.q)
  }
  if ("filters" in state) {
    for (const name of [...next.keys()]) if (name.startsWith(n.filter)) next.delete(name)
    for (const [column, values] of Object.entries(state.filters ?? {})) for (const v of values) next.append(`${n.filter}${column}`, v)
  }
  if ("page" in state) {
    if (state.page && state.page > 0) next.set(n.page, String(state.page + 1))
    else next.delete(n.page)
  }
  return next
}
