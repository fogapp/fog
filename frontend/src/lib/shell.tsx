// What fog's own pages show of the apps (docs/shell-contract.md): the apps
// this person may open, and for an app that asked, its entry beside fog's
// own, its count, and what it does with a person. An app lives on its own
// address, so an entry always opens there, in its own tab.

import { useQuery } from "@tanstack/react-query";
import { Bell, Book, Calendar, FileText, Film, House, Image, LayoutGrid, MessageSquare, Music, Rss, Star, Users, Wallet, type LucideIcon } from "lucide-react";
import type { ShellApp } from "../api";
import { shellQuery } from "../queries";

// The icons an entry may ask for (build.ShellIcons).
const ICONS: Record<string, LucideIcon> = {
  "message-square": MessageSquare, calendar: Calendar, rss: Rss, film: Film, home: House,
  book: Book, wallet: Wallet, image: Image, music: Music, "file-text": FileText,
  users: Users, bell: Bell, star: Star, "layout-grid": LayoutGrid,
};

export function shellIcon(name: string | undefined): LucideIcon {
  return (name && ICONS[name]) || LayoutGrid;
}

// The apps this person may open. Counts move without the page being asked
// to: read again each minute, and when the tab comes back.
export function useShell(): ShellApp[] {
  const q = useQuery({ ...shellQuery, refetchInterval: 60_000, refetchOnWindowFocus: true });
  return q.data?.apps ?? [];
}

// What an app's name looks like to a person: its entry's label, or its name
// with a capital.
export function shellLabel(app: ShellApp): string {
  return app.nav?.label ?? app.app.charAt(0).toUpperCase() + app.app.slice(1);
}
