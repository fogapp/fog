// fog's table parts: shadcn's table, in fog's look, for any table. A small
// static one (a diff, a key/value list, a form laid out in rows) is built
// from these directly; fog-data-table builds its tables from them too, so
// both read alike.
//
// What differs from shadcn's:
// - Row hover, a selected row and the open row are fog-ui's table surfaces
//   (--fog-table-hover, -selected, -active; theme.css), which default to
//   `accent` (TOKENS.md: the neutral hover surface) and tints of `primary`.
//   shadcn uses `muted`, which half of fog's apps still call a text colour,
//   and an app whose accent is its brand colour points them elsewhere.
// - Table is fog's own: shadcn's wraps every table in a sideways scroller,
//   which stops a header sticking to the page. Here `scroll` asks for one.
// - Headers are the quiet small label every fog app already draws.
// - Density: `compact` tightens every cell of a table. The outer cells keep
//   a wider gutter (`inset`) so a table edge to edge in a card lines up with
//   the card's own padding.
import * as React from "react"
import { cn } from "cn"
import {
  TableBody as ShadcnTableBody,
  TableCaption as ShadcnTableCaption,
  TableFooter as ShadcnTableFooter,
  TableHeader as ShadcnTableHeader,
} from "@/fog-ui/ui/table"
import { ROW_CLASS, ROW_CLASS_STILL, cellClass, headClass, type TableDensity } from "@/fog-ui/fog/table-classes"

export type { TableDensity }

interface TableLook {
  density: TableDensity
  inset: boolean
}

const TableLookContext = React.createContext<TableLook>({ density: "default", inset: true })

export interface TableProps extends React.ComponentProps<"table"> {
  density?: TableDensity
  /** A wider gutter on the first and last cell of every row. Default true. */
  inset?: boolean
  /**
   * Fixed layout: columns take the widths their classes ask for and the rest
   * goes to the columns that asked for none, so the table fits its box
   * instead of growing past it (give one column `truncate`). Default false.
   */
  fixed?: boolean
  /** Wrap in a box that scrolls sideways when the table is wider than it. Default true. */
  scroll?: boolean
  /** Classes for the scrolling box. */
  containerClassName?: string
}

export function Table({ className, density = "default", inset = true, fixed = false, scroll = true, containerClassName, ...props }: TableProps) {
  const look = React.useMemo(() => ({ density, inset }), [density, inset])
  const table = (
    <table
      data-slot="table"
      data-density={density}
      className={cn("w-full caption-bottom border-collapse text-left text-sm", fixed && "table-fixed", className)}
      {...props}
    />
  )
  return (
    <TableLookContext.Provider value={look}>
      {scroll ? (
        <div data-slot="table-container" className={cn("relative w-full overflow-x-auto", containerClassName)}>
          {table}
        </div>
      ) : (
        table
      )}
    </TableLookContext.Provider>
  )
}

export function TableHeader({ className, ...props }: React.ComponentProps<"thead">) {
  return <ShadcnTableHeader className={cn("[&_tr]:border-border", className)} {...props} />
}

export function TableBody(props: React.ComponentProps<"tbody">) {
  return <ShadcnTableBody {...props} />
}

export function TableFooter({ className, ...props }: React.ComponentProps<"tfoot">) {
  return <ShadcnTableFooter className={cn("border-border bg-transparent", className)} {...props} />
}

export interface TableRowProps extends React.ComponentProps<"tr"> {
  /** Ticked in a selection: tinted. */
  selected?: boolean
  /** The row whose detail is open beside the table, or that the keyboard is on. */
  active?: boolean
  /** Lights up under the pointer. Default true; off for header and total rows. */
  hover?: boolean
}

export function TableRow({ className, selected, active, hover = true, ...props }: TableRowProps) {
  return (
    <tr
      data-slot="table-row"
      data-state={selected ? "selected" : undefined}
      data-active={active ? "" : undefined}
      className={className ? cn(hover ? ROW_CLASS : ROW_CLASS_STILL, className) : hover ? ROW_CLASS : ROW_CLASS_STILL}
      {...props}
    />
  )
}

export function TableHead({ className, ...props }: React.ComponentProps<"th">) {
  const look = React.useContext(TableLookContext)
  const base = headClass(look.density, look.inset)
  return <th data-slot="table-head" className={className ? cn(base, className) : base} {...props} />
}

export function TableCell({ className, ...props }: React.ComponentProps<"td">) {
  const look = React.useContext(TableLookContext)
  const base = cellClass(look.density, look.inset)
  return <td data-slot="table-cell" className={className ? cn(base, className) : base} {...props} />
}

export function TableCaption({ className, ...props }: React.ComponentProps<"caption">) {
  return <ShadcnTableCaption className={cn("text-muted-foreground", className)} {...props} />
}
