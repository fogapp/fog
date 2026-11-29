// The one line that replaces a confirm dialog: the thing already happened,
// here is how to undo it, and it goes away by itself. Delete without asking
// is only honest when undo is this close.
//
// fog-ui's toaster (sonner) shows it; <Toasts /> in main.tsx renders the
// one stack every page shares, so a toast outlives the page that raised it.

import { toast } from "sonner";

export interface Note {
  message: string;
  undo?: () => void;
  tone?: "ok" | "error";
}

export function notify({ message, undo, tone }: Note) {
  const action = undo ? { label: "Undo", onClick: undo } : undefined;
  // An error stays a little longer: it's the one you need to read.
  if (tone === "error") toast.error(message, { action, duration: 10_000 });
  else toast(message, { action });
}
