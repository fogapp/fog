// Maintenance: where an operator works on their own fog. The box is expected
// to drift from upstream — fixes and changes made here, releases coming down
// on top of them — and this page shows that drift and the work behind it.
// See docs/maintenance.md.
//
// No page title: the breadcrumb overhead already names the page, so it opens
// on its tab strip. Cases is the default tab, so an Inbox link to
// /maintenance?case=12 lands on it without naming the tab.

import Subheader from "../components/Subheader";
import { TabPanel, Tabs, useTabParam } from "../components/Tabs";
import { GUTTER } from "../components/Layout";
import Cases from "./maintenance/Cases";
import Drift from "./maintenance/Drift";

const TABS = ["cases", "changes"] as const;

export default function Maintenance() {
  const [tab, setTab] = useTabParam(TABS);
  return (
    <Tabs value={tab} onChange={setTab} className="flex h-[calc(100vh-3.5rem)] min-h-[24rem] flex-col">
      <Subheader
        label="Maintenance view"
        items={[
          { id: "cases", label: "Cases" },
          { id: "changes", label: "Changes" },
        ]}
      />
      <TabPanel value={tab} className="flex min-h-0 flex-1 flex-col">
        {tab === "cases" && <Cases />}
        {tab === "changes" && (
          <div className={`min-h-0 flex-1 overflow-y-auto ${GUTTER} py-6`}>
            <Drift />
          </div>
        )}
      </TabPanel>
    </Tabs>
  );
}
