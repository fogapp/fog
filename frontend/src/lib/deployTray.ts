// What the deploy tray and the sidebar share: the list of deploys running
// now, and which of them the tray was closed on. Closing the tray hides the
// deploys running at that moment; the sidebar then carries a quiet row that
// says they are still going and brings the tray back.
//
// Fog gives a deploy no id, so an app's name stands for its deploy until it
// leaves the live list. The set lives in memory: a reload shows everything.

import { useSyncExternalStore } from "react";
import { get, type LiveDeploysResponse } from "../api";

export const liveDeploysQuery = {
  queryKey: ["deploys", "live"] as const,
  queryFn: () => get<LiveDeploysResponse>("/api/deploys"),
  refetchInterval: (q: { state: { data?: LiveDeploysResponse } }) => ((q.state.data?.deploys.length ?? 0) > 0 ? 1500 : 5000),
};

let closed: ReadonlySet<string> = new Set();
const listeners = new Set<() => void>();

export const closedDeploys = () => closed;

export function setClosedDeploys(next: ReadonlySet<string>) {
  closed = next;
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

export const useClosedDeploys = () => useSyncExternalStore(subscribe, closedDeploys);
