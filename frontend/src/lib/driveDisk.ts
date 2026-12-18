// Which disk a Drive folder's bytes are on, and whether that disk is low.
//
// Drive is one tree, but not one disk: Apps and Content can each be bound
// from another disk, and each blobs volume under Apps from the Large app
// files' (placement.go, appfiles.go). The root's own free space says
// nothing about a folder bound from elsewhere — a 13 TB NAS root with
// 1.2 TB free once warned about /rails/storage, which was on the 207 GB
// system disk.

import type { FilesStatus } from "../api";

export interface DriveDisk {
  // What the disk is to the household: the placed folder whose disk it is,
  // or "Drive" for the root's.
  label: string;
  plural?: boolean;
  fsMount: string;
  totalBytes?: number;
  freeBytes?: number;
}

const under = (p: string, dir: string) => p === dir || p.startsWith(dir + "/");

// diskOf answers for a Drive-relative folder; undefined until Drive's status
// has landed or when it isn't usable.
export function diskOf(rel: string, fs: FilesStatus | undefined): DriveDisk | undefined {
  if (!fs?.ok) return undefined;
  const placements = fs.placements ?? [];
  const appFiles = placements.find((p) => p.folder === "App files");
  if (appFiles?.location && appFiles.volumes?.some((v) => v.bound && under(rel, v.path))) {
    return { label: "the Large app files", plural: true, fsMount: appFiles.fsMount, totalBytes: appFiles.totalBytes, freeBytes: appFiles.freeBytes };
  }
  for (const p of placements) {
    if ((p.folder === "Apps" || p.folder === "Content") && under(rel, p.folder)) {
      return { label: p.folder, fsMount: p.fsMount, totalBytes: p.totalBytes, freeBytes: p.freeBytes };
    }
  }
  return { label: "Drive", fsMount: fs.fsMount || "/", totalBytes: fs.totalBytes, freeBytes: fs.freeBytes };
}

// A disk is low when what's free is both under a tenth of it and under
// 100 GB. The share alone cried wolf on large disks (a tenth of 13 TB is
// still 1.3 TB); the floor alone would warn on every small disk at once.
const LOW_FREE_FRACTION = 0.1;
const LOW_FREE_BYTES = 100 * 1024 ** 3; // 100 GB as formatBytes writes it

export function isLow(d: DriveDisk | undefined): boolean {
  if (!d?.totalBytes || d.freeBytes === undefined) return false;
  return d.freeBytes < d.totalBytes * LOW_FREE_FRACTION && d.freeBytes < LOW_FREE_BYTES;
}

// The same disk reached through two placements (Apps inside the root, say)
// is one disk: keyed by mount and size.
export function diskKey(d: DriveDisk): string {
  return `${d.fsMount}|${d.totalBytes ?? ""}`;
}
