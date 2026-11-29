import { TabList, TabPanel, Tabs } from "fog-frontend";
import { Surface } from "../preview-lib/surface";

// One panel under the strip, named by the active tab.
export function Basic() {
  return (
    <Surface>
      <Tabs value="deploys" onChange={() => {}} className="space-y-4">
        <TabList
          label="History view"
          items={[
            { id: "deploys", label: "Deploys", count: 12 },
            { id: "revisions", label: "Config revisions", count: 4 },
          ]}
        />
        <TabPanel value="deploys">
          <p className="text-cell text-ink-muted">rev 12 · succeeded · 2 hours ago</p>
        </TabPanel>
      </Tabs>
    </Surface>
  );
}
