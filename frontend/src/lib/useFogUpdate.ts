import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { del, get, post, type QueueStatus, type SelfUpdateQueue } from "../api";
import { errorText } from "../components/Async";
import { selfUpdateQuery } from "../queries";
import { inboxSummaryKey } from "./useInbox";
import { usePollUntilRestart } from "./usePollUntilRestart";

// Fog's own update, from either surface that offers it (the bell and
// Settings › Updates). Asked for while apps are deploying, the server
// queues it instead of refusing: it installs itself at the next moment
// nothing is deploying, and holds back auto-updates, push-to-deploy and
// scheduled backups until then. This hook follows the queue — polled
// cheaply while it waits — and turns into the usual restart poll once the
// queue empties because the update went in.

const fogUpdateQueueKey = ["self-update-queue"] as const;

export function useFogUpdate(currentVersion: string | undefined, serverQueued: QueueStatus | undefined) {
  const qc = useQueryClient();
  const restart = usePollUntilRestart();
  const [error, setError] = useState("");
  const [starting, setStarting] = useState(false);
  // Queued by this click, before any poll has said so.
  const [justQueued, setJustQueued] = useState<QueueStatus | null>(null);
  // A cancel empties the queue too; that emptying is not an install.
  const [cancelling, setCancelling] = useState(false);

  const expectQueue = !!(justQueued || serverQueued) && !restart.waiting && !restart.timedOut;
  const poll = useQuery({
    queryKey: fogUpdateQueueKey,
    queryFn: () => get<SelfUpdateQueue>("/api/system/self-update/queue"),
    // Once given up there is nothing left to watch.
    enabled: (q) => expectQueue && !q.state.data?.gaveUp,
    refetchInterval: 3000,
    retry: false,
  });
  // The poll's answer once it has one; until then, what was known.
  const queued = expectQueue ? (poll.data ? poll.data.queued : justQueued ?? serverQueued ?? null) : null;
  const gaveUp = poll.data?.gaveUp ?? "";

  // The queue emptied (or fog stopped answering) without a cancel: the
  // update is installing. Wait for the new version as a direct update does.
  const emptied = expectQueue && !cancelling && !gaveUp && (poll.isError || (poll.data != null && poll.data.queued === null));
  const begin = restart.begin;
  useEffect(() => {
    if (emptied) begin({ isUp: (s) => !!s.version && s.version !== currentVersion });
  }, [emptied, currentVersion, begin]);

  async function apply() {
    setError("");
    setStarting(true);
    try {
      const res = await post<{ restarting?: boolean; queued?: QueueStatus }>("/api/system/self-update");
      if (res.queued) {
        // An answer about an earlier queue must not read as this one emptying.
        qc.removeQueries({ queryKey: fogUpdateQueueKey });
        setJustQueued(res.queued);
        void qc.invalidateQueries({ queryKey: inboxSummaryKey });
        return;
      }
    } catch (e) {
      setError(errorText(e, "The update couldn't be started"));
      return;
    } finally {
      setStarting(false);
    }
    restart.begin({ isUp: (s) => !!s.version && s.version !== currentVersion });
  }

  async function cancel() {
    setError("");
    setCancelling(true);
    try {
      await del("/api/system/self-update/queue");
    } catch (e) {
      setCancelling(false);
      setError(errorText(e, "Couldn't cancel the queued update"));
      return;
    }
    setJustQueued(null);
    qc.removeQueries({ queryKey: fogUpdateQueueKey });
    await Promise.all([
      qc.invalidateQueries({ queryKey: inboxSummaryKey }),
      qc.invalidateQueries({ queryKey: selfUpdateQuery.queryKey }),
    ]);
    qc.removeQueries({ queryKey: fogUpdateQueueKey });
    setCancelling(false);
  }

  return { apply, cancel, cancelling, queued, gaveUp, error, starting, restart };
}

// One sentence on what a queued update is waiting for.
export function queuedText(q: QueueStatus): string {
  const apps = q.waitingOn ?? [];
  const waiting = apps.length === 0
    ? "Nothing is deploying now — installing…"
    : `Waiting for ${apps.join(", ")} to finish ${apps.length === 1 ? "its deploy" : "their deploys"}.`;
  return `Update queued. ${waiting} Automatic deploys and scheduled backups are held until it's done.`;
}
