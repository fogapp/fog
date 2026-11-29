---
category: Layout
---
The strip of a `Tabs`; it must sit inside one. `pills` (default) for a strip inside a page, `underline` for the strip under a `PageHeader`, `chips` for a small switch inside a section (an app's docs). Each item is `{ id, label, count?, hot? }`; counts render as a `Badge`. `label` is the tablist's aria-label. Set `inline` when the strip sits in a row that already draws its own hairline (the app page's subheader): it then brings no bottom border or padding of its own.

## Examples

```jsx
<Tabs value="logs" onChange={setTab}>
  <TabList variant="underline" label="App sections" items={[{ id: "overview", label: "Overview" }, { id: "logs", label: "Logs" }]} />
</Tabs>
```
