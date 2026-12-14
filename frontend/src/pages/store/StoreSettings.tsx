// The app store's own settings, behind the cog on its search row
// (/apps/new?settings=1): the catalogs the store is built from
// (Catalogs.tsx), and which of their entries appear when adding an app.
// The whole catalog as one table — the icon and the name, what kind of
// thing it is, whether this machine can run it, whether it is already
// here — and a switch per row. The switch is the only control; the name
// opens the listing for anyone who wants to read before deciding.

import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient, useMutation } from "@tanstack/react-query";
import { put, type CatalogEntry } from "../../api";
import AppIcon from "../../components/AppIcon";
import CertifiedBadge from "../../components/CertifiedBadge";
import PageHeader from "../../components/PageHeader";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import Field, { TextArea } from "../../components/Field";
import Toggle from "../../components/Toggle";
import { useApps } from "../../lib/useApps";
import { approx } from "../../lib/useCapacity";
import { useFlash } from "../../lib/useFlash";
import { paths } from "../../lib/paths";
import { useErrorLine } from "../../lib/useErrorLine";
import Catalogs from "./Catalogs";
import { useSettingsForm } from "../settings/useSettingsForm";
import { catalogQuery, settingsQuery } from "../../queries";
import { DataTable } from "@/fog-ui/fog/data-table";
import { applyConditions } from "@/fog-ui/fog/table-engine";
import { TableFilterBar, TableFrame, type FilterField } from "@/fog-ui/fog/table-filter-bar";
import { useUrlConditions } from "../../lib/useUrlConditions";

export default function StoreSettings() {
  const qc = useQueryClient();
  const catalog = useQuery({
    ...catalogQuery,
  });
  const apps = useApps();
  const installed = new Set((apps.data ?? []).map((a) => a.name));
  const [saved, flashSaved] = useFlash(1500);
  const err = useErrorLine();
  const [filter, setFilter] = useState("");
  const filters = useUrlConditions({ fields: ["category", "inStore"] });

  const enabled = new Set(catalog.data?.enabled ?? []);

  const save = useMutation({
    mutationFn: (ids: string[]) => put("/api/settings", { catalog_enabled: JSON.stringify(ids) }),
    onMutate: err.clear,
    onSuccess: async () => {
      // Awaited: the switches only settle once the server's list is back,
      // so a rejected toggle never leaves one flipped.
      await Promise.all([
        qc.invalidateQueries({ queryKey: catalogQuery.queryKey }),
        qc.invalidateQueries({ queryKey: settingsQuery.queryKey }),
      ]);
      flashSaved("Saved ✓");
    },
    onError: err.fail("Save failed"),
  });

  function toggle(id: string, on: boolean) {
    const next = new Set(enabled);
    if (on) next.add(id);
    else next.delete(id);
    save.mutate([...next]);
  }

  const entries = catalog.data?.entries ?? [];
  const categories = [...new Set(entries.map((e) => e.category).filter(Boolean))].sort();
  const fields: FilterField<CatalogEntry>[] = [
    { key: "category", label: "Category", kind: "choice", options: categories.map((c) => ({ value: c, label: c })), value: (e) => e.category },
    {
      key: "inStore",
      label: "In store",
      kind: "choice",
      options: [{ value: "yes", label: "In the store" }, { value: "no", label: "Hidden" }],
      value: (e) => (enabled.has(e.id) ? "yes" : "no"),
      blank: false,
    },
  ];
  const q = filter.trim().toLowerCase();
  const rows = applyConditions(entries, fields, filters.conditions, filters.matchAll).filter(
    (e) => !q || e.title.toLowerCase().includes(q) || e.category.toLowerCase().includes(q) || e.description.toLowerCase().includes(q),
  );

  return (
    <div className="space-y-6">
      <Link to={paths.newApp} className="text-sm text-ink-muted hover:text-ink">← App store</Link>
      <PageHeader
        size="md"
        title="App store settings"
        description="The catalogs the store is built from, and the apps it offers. Switching one off hides it from the store; anything already installed keeps running."
      />
      <div className="max-w-4xl space-y-4">
        {catalog.data && <Catalogs data={catalog.data} />}
        <AppSources unsourced={catalog.data?.unsourced ?? 0} />
        <ErrorLine error={err.error} />
        {/* The columns answer to the table's own width, not the window's:
            inside the Settings frame a wide window is still a narrow table,
            and the switch column must never be the one scrolled away. */}
        {/* Unflipped switches are a statement about what's disabled — don't
            draw the table at all until the real selection is in hand. */}
        {!catalog.data && !catalog.isError && <Loading label="Loading the app catalog…" />}
        {!catalog.data && catalog.isError && (
          <LoadError label="Couldn't load the app catalog." error={catalog.error} onRetry={() => catalog.refetch()} />
        )}
        {catalog.data && (
          <TableFrame
            top="3.5rem" // under the page header (Layout), which sticks too
            toolbar={
              <TableFilterBar
                fields={fields}
                {...filters}
                search={{ value: filter, onChange: setFilter, placeholder: "Filter the catalog…" }}
                count={rows.length}
                noun="app"
                actions={
                  <>
                    {saved && <span role="status" className="text-xs text-accent">{saved}</span>}
                    <span className="px-1 text-xs tabular-nums text-ink-muted">
                      {enabled.size} of {entries.length} in the store
                    </span>
                  </>
                }
              />
            }
          >
            <DataTable
              caption="App catalog"
              rows={rows}
              rowKey={(e) => e.id}
              filtered={Boolean(q) || filters.conditions.length > 0}
              noMatch={q ? `Nothing matches “${filter.trim()}”.` : "Nothing matches these filters."}
              tableClassName="text-cell"
              columns={[
                {
                  key: "app",
                  header: "App",
                  // w-full + max-w-0: the name column takes what the others
                  // leave, and its description truncates inside that.
                  className: "w-full max-w-0",
                  cell: (e) => (
                    <div className="flex items-center gap-3">
                      <AppIcon entry={e} size={32} />
                      <div className="min-w-0">
                        <span className="flex items-center gap-1.5">
                          <Link to={paths.storeApp(e.id)} className="truncate font-medium text-ink hover:underline">{e.title}</Link>
                          {e.certified && <CertifiedBadge className="size-3.5" />}
                        </span>
                        <p className="hidden truncate text-xs text-ink-muted sm:block">{e.description}</p>
                      </div>
                    </div>
                  ),
                },
                { key: "category", header: "Category", hideBelow: "md", className: "text-ink-muted", cell: (e) => e.category },
                {
                  key: "source",
                  header: "Source",
                  hideBelow: "5xl",
                  cell: (e) =>
                    e.spec.source.type === "git" ? (
                      <span className="text-xs text-ink-muted">Git repository</span>
                    ) : (
                      <span className="font-mono text-xs text-ink-muted" title={e.spec.source.image}>
                        {(e.spec.source.image ?? "").replace(/^(docker\.io|lscr\.io|ghcr\.io)\//, "").replace(/:[^:]+$/, "")}
                      </span>
                    ),
                },
                {
                  key: "memory",
                  header: "Memory",
                  hideBelow: "3xl",
                  className: "whitespace-nowrap",
                  cell: (e) =>
                    e.footprint ? (
                      <>
                        <span className="tabular-nums text-ink-muted">~{approx(e.footprint.memory)}</span>
                        <span className="ml-2 text-xs text-ink-muted" title={`${e.footprint.cpu} on the processor`}>{e.footprint.cpu}</span>
                      </>
                    ) : (
                      <span className="text-ink-muted">—</span>
                    ),
                },
                {
                  key: "status",
                  header: "Status",
                  hideBelow: "2xl",
                  className: "text-xs",
                  cell: (e) =>
                    installed.has(e.id) ? (
                      <Link to={paths.app(e.id)} className="rounded-full bg-accent/10 px-2 py-0.5 font-medium text-accent hover:underline">
                        installed
                      </Link>
                    ) : e.blocker ? (
                      <span className="rounded-full bg-warn/10 px-2 py-0.5 font-medium text-warn" title={e.blocker}>
                        can't run here
                      </span>
                    ) : (
                      <span className="text-ink-muted">—</span>
                    ),
                },
                {
                  key: "inStore",
                  header: "In store",
                  align: "right",
                  className: "whitespace-nowrap",
                  cell: (e) => (
                    <Toggle
                      checked={enabled.has(e.id)}
                      onChange={(on) => toggle(e.id, on)}
                      disabled={save.isPending}
                      aria-label={`Show ${e.title} in the store`}
                    />
                  ),
                },
              ]}
            />
          </TableFrame>
        )}
      </div>
    </div>
  );
}

// Overrides are stored as a JSON object; here they read one per line,
// "name = clone URL", which is what a person would write.
function overridesToText(json: string): string {
  if (!json) return "";
  try {
    return Object.entries(JSON.parse(json) as Record<string, string>).map(([k, v]) => `${k} = ${v}`).join("\n");
  } catch {
    return json;
  }
}

function textToOverrides(text: string): string {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf("=");
    if (i < 1) return t; // the server refuses it, and says why
    out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return Object.keys(out).length ? JSON.stringify(out) : "";
}

// Where the household's own apps (Fin, Hub, Newtab…) are cloned from.
// A published one carries its own address; the rest need a base here, and
// until one is set they stay out of the store.
function AppSources({ unsourced }: { unsourced: number }) {
  const { value, setValue, SaveButton, loading } = useSettingsForm(["catalog_source_base", "catalog_source_overrides"]);
  const [overrides, setOverrides] = useState<string | null>(null);
  // A saved source changes which apps the store offers: re-read it.
  const qc = useQueryClient();
  const stored = useQuery(settingsQuery).data;
  const sourceKey = `${stored?.catalog_source_base ?? ""}\n${stored?.catalog_source_overrides ?? ""}`;
  useEffect(() => {
    if (stored) qc.invalidateQueries({ queryKey: catalogQuery.queryKey });
  }, [sourceKey]); // eslint-disable-line react-hooks/exhaustive-deps
  if (loading) return <Loading label="Loading app sources…" />;
  const text = overrides ?? overridesToText(value("catalog_source_overrides"));
  return (
    <section className="space-y-3 rounded-lg border border-veil-edge bg-veil p-4">
      <h3 className="font-medium text-ink">First-party app source</h3>
      {unsourced > 0 && (
        <p className="text-sm text-ink-muted">
          {unsourced} household app{unsourced === 1 ? " is" : "s are"} hidden from the store until fog knows where to clone {unsourced === 1 ? "it" : "them"} from.
        </p>
      )}
      <Field label="Repository base" value={value("catalog_source_base")}
        onChange={(e) => setValue("catalog_source_base", e.target.value)}
        placeholder="ssh://git@git.example.com/you/"
        hint="A clone URL prefix ending in /: SSH for private repositories, or https:// if they are public. Each app clones from this plus its name, e.g. …/you/fin.git. Apps already installed keep the address they were installed from." />
      <TextArea label="Per-app overrides" rows={3} value={text}
        onChange={(e) => {
          setOverrides(e.target.value);
          setValue("catalog_source_overrides", textToOverrides(e.target.value));
        }}
        placeholder="fit = ssh://git@github.com/you/fit.git"
        hint="One per line: a repository name, then its clone URL. An override beats both the base and an app's published address." />
      {SaveButton}
    </section>
  );
}
