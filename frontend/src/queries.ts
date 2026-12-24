// The reads many pages share, each defined once: its key, its URL and the
// type it answers with. A page spreads one into useQuery and adds its own
// polling; a mutation invalidates by the same queryKey, so every copy on
// screen refreshes together.

import { queryOptions } from "@tanstack/react-query";
import {
  get,
  type AppBackupStatus,
  type BackupStoreSummary,
  type CatalogResponse,
  type DisksResponse,
  type FederationInfo,
  type FileFedShare,
  type FileFedSubscription,
  type FilesBackupStatus,
  type AdminToken,
  type MCPToken,
  type MaintenanceProvider,
  type MaintenanceSettings,
  type AppDrift,
  type CaseView,
  type HandoffView,
  type IssuesResponse,
  type Me,
  type NasResponse,
  type PeopleDirectory,
  type PersonMe,
  type Shell,
  type AwayStatus,
  type ReachResponse,
  type SelfUpdateStatus,
  type Settings,
  type SetupStatus,
  type SystemStatus,
  type ConnectivityStatus,
  type DnsView,
  type RootApp,
  type TunnelStatus,
  type VpnStatus,
} from "./api";
import { peerSharesKey } from "./lib/filesFed";
import { filesKey } from "./lib/useFiles";

export const settingsQuery = queryOptions({
  queryKey: ["settings"],
  queryFn: () => get<Settings>("/api/settings"),
});

export const systemQuery = queryOptions({
  queryKey: ["system"],
  queryFn: () => get<SystemStatus>("/api/system"),
});

export const catalogQuery = queryOptions({
  queryKey: ["catalog"],
  queryFn: () => get<CatalogResponse>("/api/catalog"),
});

export const nasQuery = queryOptions({
  queryKey: ["nas"],
  queryFn: () => get<NasResponse>("/api/nas"),
});

// The federation document. Its key prefixes the ledger, mirror and
// peer-catalog reads, so invalidating it refreshes those too.
export const federationQuery = queryOptions({
  queryKey: ["federation"],
  queryFn: () => get<FederationInfo>("/api/federation"),
});

// Every outbound file share, to any peer.
export const peerSharesQuery = queryOptions({
  queryKey: peerSharesKey(),
  queryFn: () => get<{ shares: FileFedShare[] }>("/api/files/peer-shares"),
});

// Every inbound file subscription.
export const subscriptionsQuery = queryOptions({
  queryKey: [...filesKey, "subscriptions"],
  queryFn: () => get<{ subscriptions: FileFedSubscription[] }>("/api/files/subscriptions"),
});

// Whether the first-run wizard still has to run.
export const setupStatusQuery = queryOptions({
  queryKey: ["setup-status"],
  queryFn: () => get<SetupStatus>("/api/setup/status"),
});

// Who is signed in, and for a member, the person view the member shell needs.
export const meQuery = queryOptions({
  queryKey: ["me"],
  queryFn: () => get<Me>("/api/auth/me"),
});

export const personMeQuery = queryOptions({
  queryKey: ["person-me"],
  queryFn: () => get<PersonMe>("/api/people/me"),
});

// The apps the signed-in person may open, with what each asked to show in
// fog's own pages (docs/shell-contract.md).
// Everyone with an account here, and the invites still out.
export const peopleQuery = queryOptions({
  queryKey: ["people"],
  queryFn: () => get<PeopleDirectory>("/api/people"),
});

export const shellQuery = queryOptions({
  queryKey: ["shell"],
  queryFn: () => get<Shell>("/api/shell"),
});

// Away access and the public tunnel: their own pages, and the dependency list.
export const vpnQuery = queryOptions({
  queryKey: ["vpn"],
  queryFn: () => get<VpnStatus>("/api/vpn"),
});

// Whether fog can reach the Internet. Readable by every signed-in person,
// unlike /api/system.
export const connectivityQuery = queryOptions({
  queryKey: ["connectivity"],
  queryFn: () => get<ConnectivityStatus>("/api/connectivity"),
});

// Settings › Network › DNS: the saved config and the server's state.
export const dnsQuery = queryOptions({
  queryKey: ["dns"],
  queryFn: () => get<DnsView>("/api/dns"),
});

// What has arrived by each way in, and the link to open from outside.
export const awayQuery = queryOptions({
  queryKey: ["away"],
  queryFn: () => get<AwayStatus>("/api/away"),
});

export const tunnelQuery = queryOptions({
  queryKey: ["tunnel"],
  queryFn: () => get<TunnelStatus>("/api/tunnel"),
});

export const mcpTokensQuery = queryOptions({
  queryKey: ["mcp-tokens"],
  queryFn: () => get<{ tokens: MCPToken[] }>("/api/settings/mcp-tokens"),
});

export const adminTokensQuery = queryOptions({
  queryKey: ["admin-tokens"],
  queryFn: () => get<{ tokens: AdminToken[] }>("/api/settings/admin-tokens"),
});

export const maintenanceProviderQuery = queryOptions({
  queryKey: ["maintenance-provider"],
  queryFn: () => get<MaintenanceProvider>("/api/maintenance/provider"),
});

// Whether Maintenance is on, and what the mechanic does on its own. The
// sidebar, the Inbox's Investigate and Settings › Server › Maintenance all
// read it.
export const maintenanceSettingsQuery = queryOptions({
  queryKey: ["maintenance-settings"],
  queryFn: () => get<MaintenanceSettings>("/api/maintenance/settings"),
});

export const driftQuery = queryOptions({
  queryKey: ["maintenance-drift"],
  queryFn: () => get<AppDrift[]>("/api/maintenance/drift"),
  refetchInterval: 30_000,
});

export const casesQuery = queryOptions({
  queryKey: ["maintenance-cases"],
  queryFn: () => get<CaseView[]>("/api/maintenance/cases"),
  refetchInterval: 10_000,
});

// What fog has handed to Devop, and what Devop last said of each.
export const handoffsQuery = queryOptions({
  queryKey: ["maintenance-handoffs"],
  queryFn: () => get<HandoffView[]>("/api/maintenance/handoffs"),
  refetchInterval: 30_000,
});

export const reachQuery = queryOptions({
  queryKey: ["domain-reach"],
  queryFn: () => get<ReachResponse>("/api/domain/reach"),
});

// The domain page's status read (typed where it is read, in Domain.tsx);
// the reach section refreshes it after a change.
export const domainStatusKey = ["domain-status"] as const;

export const rootAppQuery = queryOptions({
  queryKey: ["domain-root-app"],
  queryFn: () => get<RootApp>("/api/domain/root-app"),
});

export const disksQuery = queryOptions({
  queryKey: ["disks"],
  queryFn: () => get<DisksResponse>("/api/system/disks"),
});

// Error groups: per app, fleet-wide, and one group's detail. A triage
// action anywhere refreshes all three.
export const appErrorsKey = ["app-errors"] as const;
export const fleetErrorsKey = ["fleet-errors"] as const;
export const errorGroupKey = ["error-group"] as const;

// The fleet's backup freshness: one row per app, plus Drive's snapshots.
export const backupsStatusQuery = queryOptions({
  queryKey: ["backups-status"],
  queryFn: () => get<{ apps: AppBackupStatus[]; files: FilesBackupStatus; store?: BackupStoreSummary }>("/api/backups/status"),
});

// Issues, one read per half of the set: open, or done. Anything that
// changes an issue invalidates issuesKey, which refreshes both.
export const issuesKey = ["issues"] as const;
export const issuesQuery = (status: "open" | "done") =>
  queryOptions({
    queryKey: [...issuesKey, status],
    queryFn: () => get<IssuesResponse>(`/api/issues?status=${status}`),
  });

// Notices are read where they are shown (inbox/Notices.tsx); an issue
// action refreshes them too.
export const noticesKey = ["notices"] as const;

// Fog's own release: what is running and what the source offers.
export const selfUpdateQuery = queryOptions({
  queryKey: ["self-update"],
  queryFn: () => get<SelfUpdateStatus>("/api/system/self-update"),
});
