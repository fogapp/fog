// The Settings frame. An area (Storage) is a short list of pages (Disks &
// shares, Drive, Backups…), and the list is in the sidebar, under the
// area's own row (components/Sidebar.tsx's SettingsNav), with every other
// area beside it. Where the sidebar can't show it — a phone, where it is a
// sheet, or folded to icons — the list is the pill strip every other page
// uses for peer views, across the top of the page.
//
// Every page opens the same way — SettingsPage: its name, one line on what
// it is for, its status, the actions that belong to the whole page — so
// the title, the answer and the buttons sit in the same place on every
// page instead of each one deciding where.

import { createContext, useContext, useEffect, type ReactNode } from "react";
import { useLocation } from "react-router-dom";
import PageHeader from "../../components/PageHeader";
import { TabNav } from "../../components/Tabs";
import { useSidebar } from "../../fog-ui/ui/sidebar";
import { paths } from "../../lib/paths";
import { settingsPageTo, type SettingsArea, type SettingsPageDef } from "../../lib/settings";

const Here = createContext<{ area: SettingsArea; page: SettingsPageDef } | null>(null);

export function SettingsFrame({ area, page, children }: { area: SettingsArea; page: SettingsPageDef; children: ReactNode }) {
  useHashLanding();
  const { isMobile, state } = useSidebar();
  const strip = (isMobile || state === "collapsed") && area.pages.length > 1;
  const to = (p: SettingsPageDef) => paths.settings(settingsPageTo(area, p));
  return (
    <Here.Provider value={{ area, page }}>
      <div className="min-w-0 max-w-4xl">
        {strip && (
          <div className="mb-6">
            <TabNav label={`${area.label} settings`} items={area.pages.map((p) => ({ id: p.id, label: p.label, to: to(p) }))} />
          </div>
        )}
        {children}
      </div>
    </Here.Provider>
  );
}

// The top of a Settings page. Title and description come from the
// Settings map unless the page has something more particular to say;
// status is the StatusLine that answers "is this working?".
export function SettingsPage({
  title,
  description,
  status,
  actions,
  children,
}: {
  title?: ReactNode;
  description?: ReactNode;
  status?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}) {
  const here = useContext(Here);
  return (
    <div className="space-y-10">
      <PageHeader size="md" title={title ?? here?.page.label} description={description ?? here?.page.blurb} actions={actions}>
        {status}
      </PageHeader>
      {children}
    </div>
  );
}

// Arriving with #policy: scroll there once the section has mounted. A
// page's sections often wait on a query, so look for a moment before
// giving up; a page change without a hash starts at the top.
function useHashLanding() {
  const { pathname, hash } = useLocation();
  useEffect(() => {
    if (!hash) {
      window.scrollTo({ top: 0 });
      return;
    }
    let tries = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = () => {
      const el = document.getElementById(decodeURIComponent(hash.slice(1)));
      if (el) el.scrollIntoView({ block: "start", behavior: "smooth" });
      else if (tries++ < 30) timer = setTimeout(look, 100);
    };
    look();
    return () => clearTimeout(timer);
  }, [pathname, hash]);
}
