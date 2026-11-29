// fog's checkbox: a native <input type="checkbox">, drawn to look like
// shadcn's, that can also say "some" (checked="indeterminate") with a dash,
// for select-all boxes.
//
// Native rather than Radix's because a long table draws one per row: a
// native box costs a fraction of a Radix one to render, and needs no
// script to be a checkbox (keyboard, form, label and screen reader all come
// with the element). The API is Radix's shape, so it reads the same.
import * as React from "react"
import { cn } from "cn"

export interface CheckboxProps extends Omit<React.ComponentProps<"input">, "type" | "checked" | "defaultChecked" | "onChange"> {
  checked?: boolean | "indeterminate"
  onCheckedChange?: (checked: boolean) => void
  onChange?: React.ChangeEventHandler<HTMLInputElement>
}

const BOX =
  "peer size-4 shrink-0 cursor-pointer appearance-none rounded-[4px] border border-input bg-transparent shadow-xs transition-shadow outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50 checked:border-primary checked:bg-primary indeterminate:border-primary indeterminate:bg-primary"

export function Checkbox({ checked, onCheckedChange, onChange, className, ref, ...props }: CheckboxProps) {
  const own = React.useRef<HTMLInputElement>(null)
  const indeterminate = checked === "indeterminate"
  React.useLayoutEffect(() => {
    if (own.current) own.current.indeterminate = indeterminate
  }, [indeterminate])
  const setRef = (el: HTMLInputElement | null) => {
    own.current = el
    if (typeof ref === "function") ref(el)
    else if (ref) ref.current = el
  }
  return (
    <span data-slot="checkbox" className={cn("relative inline-grid size-4 shrink-0 place-items-center align-middle", className)}>
      <input
        ref={setRef}
        type="checkbox"
        className={BOX}
        checked={checked === true}
        aria-checked={indeterminate ? "mixed" : undefined}
        data-state={indeterminate ? "indeterminate" : checked ? "checked" : "unchecked"}
        onChange={(event) => {
          onChange?.(event)
          onCheckedChange?.(event.target.checked)
        }}
        {...props}
      />
      <svg
        aria-hidden
        viewBox="0 0 24 24"
        className="pointer-events-none absolute hidden size-3.5 fill-none stroke-primary-foreground stroke-[3] peer-checked:block"
      >
        <path d="M20 6 9 17l-5-5" />
      </svg>
      <svg
        aria-hidden
        viewBox="0 0 24 24"
        className="pointer-events-none absolute hidden size-3.5 fill-none stroke-primary-foreground stroke-[3] peer-indeterminate:block"
      >
        <path d="M5 12h14" />
      </svg>
    </span>
  )
}
