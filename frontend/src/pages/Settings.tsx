// Settings: the overview at /settings, and every page of every area at
// /settings/<area>/<page> inside the frame that lists the area's pages —
// or, for an area that is one page (Updates), at /settings/<area>.
// This file is only the switch; each page lives in ./settings, and the
// map of areas and pages is lib/settings.ts.

import { Suspense, lazy, type ComponentType, type LazyExoticComponent } from "react";
import { Navigate, useLocation, useParams } from "react-router-dom";
import { Loading } from "../components/Async";
import { paths } from "../lib/paths";
import {
  fromOldSettingsTab, fromSystemPath, settingsArea, settingsPage, settingsPageTo, type SettingsAreaId, type SettingsTo,
} from "../lib/settings";
import { awayTab } from "./settings/away/state";
import { SettingsFrame } from "./settings/Frame";

type PageTo = Exclude<SettingsTo, SettingsAreaId>;

// Each page is its own chunk, fetched when first opened. Keyed by the
// Settings map's own addresses, so a page in the map with no component
// here is a compile error rather than a blank frame.
const PAGES: Record<PageTo, LazyExoticComponent<ComponentType>> = {
  "server/about": lazy(() => import("./settings/About")),
  "server/docker": lazy(() => import("./settings/Docker")),
  "updates/updates": lazy(() => import("./settings/Updates")),
  "server/power": lazy(() => import("./settings/Power")),
  "server/maintenance": lazy(() => import("./settings/Maintenance")),
  "server/activity": lazy(() => import("./settings/Activity")),
  "network/domain": lazy(() => import("./settings/Domain")),
  "network/dns": lazy(() => import("./settings/Dns")),
  "network/proxy": lazy(() => import("./settings/Proxy")),
  "network/away": lazy(() => import("./settings/Away")),
  "storage/disks": lazy(() => import("./settings/Disks")),
  "storage/drive": lazy(() => import("./settings/Drive")),
  "storage/database": lazy(() => import("./settings/Database")),
  "storage/backups": lazy(() => import("./settings/Backups")),
  "storage/offsite": lazy(() => import("./settings/Offsite")),
  "storage/recovery": lazy(() => import("./settings/Recovery")),
  "storage/orphans": lazy(() => import("./settings/Orphans")),
  "access/people": lazy(() => import("./settings/People")),
  "access/signin": lazy(() => import("./settings/SignIn")),
  "access/ssh": lazy(() => import("./settings/Ssh")),
  "access/ai": lazy(() => import("./settings/Ai")),
  "access/tokens": lazy(() => import("./settings/Tokens")),
  "preferences/appearance": lazy(() => import("./settings/Appearance")),
  "preferences/sidebar": lazy(() => import("./settings/Sidebar")),
  "preferences/notifications": lazy(() => import("./settings/Notifications")),
};

const Overview = lazy(() => import("./settings/Overview"));

const fallback = <Loading label="Loading…" />;

export default function Settings() {
  const { area: areaId = "", page: pageId = "" } = useParams();
  const { hash } = useLocation();
  if (!areaId) {
    return (
      <Suspense fallback={fallback}>
        <Overview />
      </Suspense>
    );
  }
  const area = settingsArea(areaId);
  if (!area) return <Navigate to={fromOldSettingsTab(areaId) ?? paths.settings()} replace />;
  // The app store's settings moved to the store itself, behind its cog.
  if (areaId === "preferences" && pageId === "app-store") return <Navigate to={paths.storeSettings} replace />;
  // The Cloudflare Tunnel page is a tab of Away access now.
  if (areaId === "network" && pageId === "tunnel") return <Navigate to={awayTab("tunnel")} replace />;
  // v0.15.23's App list page is the Sidebar page now.
  if (areaId === "preferences" && pageId === "apps") return <Navigate to={paths.settings("preferences/sidebar")} replace />;
  // Updates was a page of Server until v0.15.44; it is an area of its own.
  if (areaId === "server" && pageId === "updates") return <Navigate to={`${paths.settings("updates")}${hash}`} replace />;
  const single = area.pages.length === 1;
  const page = single ? area.pages[0] : settingsPage(areaId, pageId);
  if (!page || (single && pageId)) return <Navigate to={paths.settings(settingsPageTo(area, page ?? area.pages[0]))} replace />;
  const Page = PAGES[`${area.id}/${page.id}` as PageTo];
  return (
    <SettingsFrame area={area} page={page}>
      <Suspense fallback={fallback}>
        <Page />
      </Suspense>
    </SettingsFrame>
  );
}

// /system/<page>#<section>, the address the Settings area had before.
export function SystemRedirect() {
  const { page = "" } = useParams();
  const { hash } = useLocation();
  return <Navigate to={fromSystemPath(page, hash)} replace />;
}
