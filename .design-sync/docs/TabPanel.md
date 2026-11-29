---
category: Layout
---
The view under a `TabList`, inside the same `Tabs`: one panel, with `value` the active tab's id, so it is named by that tab. Render what the active tab shows inside it.

## Examples

```jsx
<Tabs value={tab} onChange={setTab} className="space-y-4">
  <TabList label="History view" items={[{ id: "deploys", label: "Deploys" }, { id: "revisions", label: "Config revisions" }]} />
  <TabPanel value={tab}>{tab === "deploys" ? <Deploys /> : <Revisions />}</TabPanel>
</Tabs>
```
