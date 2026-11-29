// The one bell, in the sidebar's dock. It says only what is new: errors
// and issues (notices count under Issues, where they are listed) that
// nobody has opened since they last came back. Opening one in the Inbox
// takes it off the badge (useMarkViewed); it stays on its tab's count
// until it is resolved. Feedback, and fog's own releases, have their own
// homes — the Inbox's Feedback tab, and Settings › Server › Updates.

import { useState } from "react";
import { Popover } from "radix-ui";
import { Link } from "react-router-dom";
import Badge from "./Badge";
import { paths } from "../lib/paths";
import { useInboxCounts } from "../lib/useInbox";

// The bell is the dock's (fog-ui's SidebarDock), at the foot of the
// sidebar; this is its panel. It wraps the dock so the bell
// (`InboxBellTrigger`, which the dock fills in with its icon, count and
// label) can open it from inside.
export function InboxPopover({ children, onGo }: { children: React.ReactNode; onGo?: () => void }) {
  const [open, setOpen] = useState(false);
  const counts = useInboxCounts();
  const go = () => {
    setOpen(false);
    onGo?.();
  };

  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      {children}
      <Popover.Portal>
        <Popover.Content
          side="right"
          align="end"
          sideOffset={8}
          collisionPadding={8}
          // Collapsing the sidebar (⌘B) slides the bell over 200ms without
          // resizing or scrolling anything, so the default strategy never
          // re-measures and the panel is left floating where the edge was.
          // Re-place it every frame while open so it rides the sidebar's edge.
          updatePositionStrategy="always"
          aria-label="Inbox summary"
          className="z-50 w-96 max-w-[calc(100vw-1rem)] overflow-hidden rounded-xl border border-veil-edge bg-fog-900 shadow-xl shadow-black/40"
        >
          <ul className="divide-y divide-divider">
            <Row
              to={paths.inbox("errors")}
              label="Errors"
              count={counts.unviewed.errors}
              open={counts.errors}
              hot={counts.unviewed.errors > 0}
              hint={hint(counts.unviewed.errors, counts.errors, "nothing broken")}
              onGo={go}
            />
            <Row
              to={paths.inbox("issues")}
              label="Issues"
              count={counts.unviewed.issues}
              open={counts.issues.total + counts.notices}
              hint={hint(counts.unviewed.issues, counts.issues.total + counts.notices, "configuration checks out")}
              onGo={go}
            />
          </ul>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

/** The bell's button: the dock gives it its icon, count and label. */
export function InboxBellTrigger(props: React.ComponentProps<"button">) {
  return (
    <Popover.Trigger asChild>
      <button type="button" {...props} />
    </Popover.Trigger>
  );
}

// The badge is what is new; the ✓ only when nothing is open at all — an
// open error you have already looked at is not "all clear".
function Row({ to, label, count, open, hot, hint, onGo }: {
  to: string; label: string; count: number; open: number; hot?: boolean; hint: string; onGo: () => void;
}) {
  return (
    <li>
      <Link to={to} onClick={onGo} className="flex items-center gap-3 px-4 py-2.5 hover:bg-fog-800">
        <span className="w-16 shrink-0 text-sm font-medium text-ink">{label}</span>
        <span className="min-w-0 flex-1 truncate text-xs text-ink-muted">{hint}</span>
        {count > 0 ? <Badge count={count} hot={hot} /> : open === 0 && <span className="text-xs text-accent">✓</span>}
      </Link>
    </li>
  );
}

// "2 new · 5 open": what the badge counts, then what is still open.
function hint(fresh: number, open: number, none: string): string {
  if (open === 0) return none;
  return [fresh > 0 && `${fresh} new`, `${open} open`].filter(Boolean).join(" · ");
}
