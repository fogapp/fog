---
category: Layout
---
Tabs over a panel: peer views of the same thing, one shown at a time. `Tabs` is the root (`value` + `onChange`; it renders a block — give it the classes of the container that holds strip and panel), `TabList` the strip inside it, `TabPanel value={active}` the view below, named by its tab. The strip is one Tab stop and the arrows switch tabs. Tabs that go to other pages are links in a nav, not these. Filters are not tabs.

## Examples

```jsx
<Tabs value={tab} onChange={setTab} className="space-y-4">
  <TabList label="Inbox" items={[
    { id: "all", label: "All", count: 9 },
    { id: "errors", label: "Errors", count: 2, hot: true },
    { id: "done", label: "Done" },
  ]} />
  <TabPanel value={tab}>…</TabPanel>
</Tabs>
```
