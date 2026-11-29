import { TabList, TabPanel, Tabs } from "fog-frontend";
import { useState } from "react";
import { Surface } from "../preview-lib/surface";

// Tabs holds the strip and the active panel; the active id is the caller's.
export function Pills() {
  const [tab, setTab] = useState("kits");
  return (
    <Surface>
      <Tabs value={tab} onChange={setTab} className="space-y-4">
        <TabList
          label="Backup views"
          items={[
            { id: "kits", label: "Kits" },
            { id: "schedule", label: "Schedule" },
            { id: "offsite", label: "Offsite" },
          ]}
        />
        <TabPanel value={tab}>
          <p className="text-sm text-ink-muted">The {tab} view.</p>
        </TabPanel>
      </Tabs>
    </Surface>
  );
}

export function Underline() {
  const [tab, setTab] = useState("logs");
  return (
    <Surface>
      <Tabs value={tab} onChange={setTab} className="space-y-4">
        <TabList
          variant="underline"
          label="App sections"
          items={[
            { id: "overview", label: "Overview" },
            { id: "logs", label: "Logs" },
            { id: "settings", label: "Settings" },
            { id: "backups", label: "Backups" },
          ]}
        />
        <TabPanel value={tab}>
          <p className="text-sm text-ink-muted">The {tab} view.</p>
        </TabPanel>
      </Tabs>
    </Surface>
  );
}
