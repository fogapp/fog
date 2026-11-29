// A right-click menu: the verbs that apply to what was clicked, at the
// pointer. Generic — items in, one callback out.
//
// fog-ui's dropdown menu (Radix) does the work: arrow keys and a typed
// letter walk the items, Enter chooses, Escape or a click away closes it,
// and it is kept on screen. It anchors to an empty point at the pointer.
// Non-modal, so a right-click on another row while it is open closes it
// and opens that row's menu, as a desktop's does.

import { useState, type ReactNode } from "react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/fog-ui/ui/dropdown-menu";

export interface MenuItem {
  label?: ReactNode;
  onSelect?: () => void;
  disabled?: boolean;
  danger?: boolean;
  shortcut?: string;
  // A separator: renders a rule, nothing else.
  separator?: boolean;
}

type Props = { x: number; y: number; items: MenuItem[]; onClose: () => void };

// A right-click elsewhere while one is open is a new menu, not this one
// moved: it anchors afresh and remembers the new row.
export default function ContextMenu(props: Props) {
  return <PointMenu key={`${props.x},${props.y}`} {...props} />;
}

function PointMenu({ x, y, items, onClose }: Props) {
  // Whatever had focus before (the row, as a rule) gets it back; the
  // anchor Radix would return it to is an empty point.
  const [opener] = useState(() => (document.activeElement instanceof HTMLElement ? document.activeElement : null));
  return (
    <DropdownMenu open modal={false} onOpenChange={(open) => !open && onClose()}>
      <DropdownMenuTrigger asChild>
        <span aria-hidden className="pointer-events-none fixed size-0" style={{ left: x, top: y }} />
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="start"
        sideOffset={2}
        collisionPadding={4}
        className="min-w-48"
        onContextMenu={(e) => e.preventDefault()}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          // Unless the choice opened something that took focus (a dialog).
          if (document.activeElement === document.body || !document.activeElement) opener?.focus({ preventScroll: true });
        }}
      >
        <MenuItems items={items} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// The items of a fog-ui menu, from the same list a context menu takes, so a
// button's menu (People's ⋯) and a right-click menu are written alike.
export function MenuItems({ items }: { items: MenuItem[] }) {
  return items.map((it, i) =>
    it.separator ? (
      <DropdownMenuSeparator key={i} />
    ) : (
      <DropdownMenuItem key={i} disabled={it.disabled} variant={it.danger ? "destructive" : "default"} onSelect={it.onSelect}>
        <span className="flex-1">{it.label}</span>
        {it.shortcut && <DropdownMenuShortcut>{it.shortcut}</DropdownMenuShortcut>}
      </DropdownMenuItem>
    ),
  );
}
