import { useQuery } from "@tanstack/react-query";
import { connectivityQuery } from "../queries";

// Whether fog can reach the Internet, as the server last judged it
// (internal/connectivity). Polled, so a page left open learns of an outage
// within half a minute and of its end as soon.
export function useConnectivity() {
  const c = useQuery({ ...connectivityQuery, refetchInterval: 30_000, staleTime: 15_000 });
  return c.data;
}

// True when this page was reached by address rather than by one of the
// household's names: an IP, a .local name, a bare hostname.
export function openedByAddress(hostname = window.location.hostname): boolean {
  return (
    /^[\d.]+$/.test(hostname) ||
    hostname.includes(":") ||
    !hostname.includes(".") ||
    hostname.endsWith(".local") ||
    hostname.endsWith(".lan")
  );
}

// The household's names are records in a public DNS zone. With the Internet
// down a device can't look them up, and someone who has had to open fog by
// address is someone whose names have stopped working.
export function useNamesDown(): boolean {
  const c = useConnectivity();
  return c?.state === "offline" && openedByAddress();
}

// Where an app's Open button goes: its HTTPS name, or — when names are down
// and the app has a direct port — that port on the address this page was
// itself reached at, which is known to work.
export function appOpenURL(host: string | null | undefined, hostPort: number | undefined, namesDown: boolean): string | null {
  const direct = hostPort && hostPort > 0 ? `http://${window.location.hostname}:${hostPort}` : null;
  if (namesDown && direct) return direct;
  if (host) return `https://${host}`;
  return direct;
}

// "14:02" for today, "Tue 14:02" otherwise.
export function sinceLabel(since: string | undefined): string {
  if (!since) return "";
  const t = new Date(since);
  if (Number.isNaN(t.getTime())) return "";
  const time = t.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return t.toDateString() === new Date().toDateString()
    ? time
    : `${t.toLocaleDateString([], { weekday: "short" })} ${time}`;
}
