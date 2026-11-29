// fog-table's classes as plain strings, worked out once per look instead of
// once per cell. A long table's cells are its bulk: fog-data-table draws its
// body cells straight from these rather than through TableCell, so merging
// classes doesn't run thousands of times a render. TableHead and TableCell
// use the same strings, so both read alike.
import { cn } from "cn"

export type TableDensity = "default" | "compact"

// shadcn's own (ui/table.tsx), restated so a cell drawn without TableCell
// is the same cell. Keep in step when shadcn's table is pulled again.
const SHADCN_ROW = "border-b transition-colors"
const SHADCN_HEAD =
  "h-10 px-2 text-left align-middle font-medium whitespace-nowrap text-foreground [&:has([role=checkbox])]:pr-0 [&>[role=checkbox]]:translate-y-[2px]"
const SHADCN_CELL = "p-2 align-middle whitespace-nowrap [&:has([role=checkbox])]:pr-0 [&>[role=checkbox]]:translate-y-[2px]"

const HEAD = { default: "h-auto px-3 py-2.5", compact: "h-auto px-2 py-1.5" } as const
const CELL = { default: "px-3 py-2.5", compact: "px-2 py-1" } as const
const INSET = "first:pl-4 last:pr-4"

const ROW_STATES =
  "has-aria-expanded:bg-transparent data-[state=selected]:bg-(--fog-table-selected) data-active:bg-(--fog-table-active)"

/** A row: hover, selected (data-state="selected") and active (data-active) tints. */
export const ROW_CLASS = cn(SHADCN_ROW, "border-border hover:bg-(--fog-table-hover)", ROW_STATES)
/** A row that doesn't light up under the pointer: headers, totals, bands. */
export const ROW_CLASS_STILL = cn(SHADCN_ROW, "border-border hover:bg-transparent", ROW_STATES)

const heads = new Map<string, string>()
const cells = new Map<string, string>()

export function headClass(density: TableDensity, inset: boolean): string {
  const key = `${density}${inset}`
  let found = heads.get(key)
  if (!found) {
    found = cn(SHADCN_HEAD, HEAD[density], inset && INSET, "text-xs font-medium text-muted-foreground", density === "compact" && "text-[0.6875rem]")
    heads.set(key, found)
  }
  return found
}

export function cellClass(density: TableDensity, inset: boolean): string {
  const key = `${density}${inset}`
  let found = cells.get(key)
  if (!found) {
    found = cn(SHADCN_CELL, CELL[density], inset && INSET, "whitespace-normal", density === "compact" && "text-xs")
    cells.set(key, found)
  }
  return found
}
