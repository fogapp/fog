import { TabList, Tabs } from "fog-frontend";
import { Surface } from "../preview-lib/surface";

// Counts ride on the tab as badges; hot when someone should look.
export function WithCounts() {
  return (
    <Surface>
      <Tabs value="all" onChange={() => {}}>
        <TabList
          label="Inbox"
          items={[
            { id: "all", label: "All", count: 9 },
            { id: "errors", label: "Errors", count: 2, hot: true },
            { id: "updates", label: "Updates", count: 7 },
            { id: "done", label: "Done" },
          ]}
        />
      </Tabs>
    </Surface>
  );
}

// Inline: the strip sits in a row that draws its own hairline (the
// subheader), so it brings no bottom border or padding of its own.
export function Inline() {
  return (
    <Surface className="p-0">
      <Tabs value="overview" onChange={() => {}}>
        <div className="flex items-end justify-between gap-4 border-b border-hair px-4">
          <TabList
            variant="underline"
            inline
            label="Inbox view"
            items={[
              { id: "overview", label: "Issues", count: 3, hot: true },
              { id: "errors", label: "Errors" },
              { id: "feedback", label: "Feedback" },
            ]}
          />
          <span className="pb-2 text-hint text-ink-muted">updated 2m ago</span>
        </div>
      </Tabs>
    </Surface>
  );
}

// Chips: a small switch inside a section (an app's docs).
export function Chips() {
  return (
    <Surface>
      <Tabs value="readme" onChange={() => {}}>
        <TabList
          variant="chips"
          label="Documentation"
          items={[
            { id: "readme", label: "Readme" },
            { id: "getting-started", label: "Getting started" },
            { id: "fog", label: "Fog" },
          ]}
        />
      </Tabs>
    </Surface>
  );
}
