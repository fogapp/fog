// The mount that makes a folder one of the Large app files: a volume the
// app marks "blobs" — attachments, archives, uploads it keeps for itself.
// Its badge says whose they are and, once they live elsewhere, where; the
// files inside are the app's to read, often encrypted, never a library.
export function largeAppFiles(n: { mounts?: { class?: string; app: string; location?: string }[] }) {
  return (n.mounts ?? []).find((m) => m.class === "blobs");
}
