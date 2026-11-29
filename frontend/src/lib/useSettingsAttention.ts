// What in Settings wants a look, for the dot on the dock's cog: apps overdue
// for a backup, and apps with something newer. The same queries the
// settings submenu's badges read (SettingsBadges), so the cog can never say
// what the page then denies.

import { useQuery } from "@tanstack/react-query";
import { useApps } from "./useApps";
import { backupsStatusQuery } from "../queries";

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

export function useSettingsAttention(enabled = true): string | undefined {
  const status = useQuery({ ...backupsStatusQuery, refetchInterval: 60_000, enabled });
  const apps = useApps({ refetchInterval: 15000 });
  if (!enabled) return undefined;
  const stale = (status.data?.apps.filter((a) => a.stale).length ?? 0) + (status.data?.files?.stale ? 1 : 0);
  const updates = apps.data?.filter((a) => a.updateAvailable).length ?? 0;
  const reasons = [
    stale > 0 && `${plural(stale, "backup", "backups")} overdue`,
    updates > 0 && `${plural(updates, "app update", "app updates")} waiting`,
  ].filter(Boolean);
  return reasons.length > 0 ? reasons.join(", ") : undefined;
}
