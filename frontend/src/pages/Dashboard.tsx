import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import { post, type AppStatus } from "../api";
import { LoadError, Loading, Spinner, StaleNote, errorText, phaseOf } from "../components/Async";
import Button from "../components/Button";
import { IconButton, OpenGlyph, PlayGlyph, StopGlyph } from "./app/Actions";
import { SectionHead } from "../components/Section";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/fog-ui/ui/dropdown-menu";
import { useFlash } from "../lib/useFlash";
import MetricsRibbon from "../components/MetricsRibbon";
import { appsKey, useApps } from "../lib/useApps";
import { paths } from "../lib/paths";
import { appOpenURL, useNamesDown } from "../lib/connectivity";
import { Hint } from "@/fog-ui/fog/hint";
import { DataTable, type Column } from "@/fog-ui/fog/data-table";
import { layoutApps, orderedSections, topEntries, useArrangement } from "../lib/arrangement";
import { useStarredApps } from "../lib/useStarredApps";
import { StateDot } from "../components/StateBadge";

// Home is the host and every app. What needs a human — errors, issues,
// notices, a fog release — is the bell's job in the header, and saying it
// twice only splits the one attention channel that exists; environment
// warnings and a missing Docker are issues now, so they arrive there too.
// What stays here is what belongs to a row: an app's update pill, its open
// error count, a staged restore.
export default function Dashboard() {
  return (
    // The ribbon sits flush under the header by design; the padding at the
    // bottom is only so the last row isn't jammed against the window.
    <div className="space-y-6 pb-6">
      <MetricsRibbon />
      <AppsTable />
    </div>
  );
}

// The apps are laid out as the person arranged their sidebar
// (lib/arrangement.ts): the Apps list, then each folder in view under its
// own heading, in the sidebar's order. An app another depends on has no
// row of its own unless they added it — it rides on the row of the app
// that needs it, as a link with its state — and what is left out
// altogether is counted at the foot, with the way to change that.
//
// Apps as a control surface, not a gallery: every row can be started, stopped,
// updated, or backed up right here — the app page is for digging in, and a
// click on the row goes there.

// The table is the page, so it runs to the window's edges like the ribbon
// above it — <main> adds no padding — and the outer cells carry the page
// gutter themselves so the columns still line up with everything else.
// Keep these in step with Layout's PAGE_PAD.
const GUTTER_L = "pl-4 sm:pl-6 lg:pl-8";
const GUTTER_R = "pr-4 sm:pr-6 lg:pr-8";

// Running first, then deploying, trouble, stopped, and not-yet-real states.
function stateRank(a: AppStatus): number {
  if (a.deploying) return 1;
  if (a.state === "running") return a.healthy === false ? 2 : 0;
  if (a.state === "new" || a.state === "missing") return 4;
  return 3;
}

function AppsTable() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const namesDown = useNamesDown();
  const [note, flash] = useFlash();

  const apps = useApps({ stats: true, refetchInterval: 5000 });
  const data = apps.data;

  // Awaited so a button stops saying "…" only once the row behind it has
  // actually been refetched — never a beat before. The whole ["apps"] prefix,
  // not just this table's stats view: the sidebar list reads the same fact,
  // and a stopped app must lose its green dot everywhere at once.
  const refresh = () => qc.invalidateQueries({ queryKey: appsKey });

  const action = useMutation({
    mutationFn: ({ name, action }: { name: string; action: string }) =>
      post(`/api/apps/${name}/actions`, { action }),
    onSuccess: refresh,
    onError: (e) => flash(errorText(e, "Action failed")),
  });
  const update = useMutation({
    mutationFn: (name: string) => post(`/api/apps/${name}/update`),
    onSuccess: refresh,
    onError: (e) => flash(errorText(e, "Update failed")),
  });
  const backup = useMutation({
    mutationFn: (name: string) => post(`/api/apps/${name}/backups`),
    onSuccess: (_d, name) => flash(`Backed up ${name} ✓`),
    onError: (e) => flash(errorText(e, "Backup failed")),
  });

  const phase = phaseOf(apps, data?.length);
  const arrangement = useArrangement();
  const starred = useStarredApps();
  const layout = layoutApps(data ?? [], arrangement, starred);
  // The folders in the sidebar's order. The Apps table leads whatever its
  // place there: it carries the page's heading and the way to add an app.
  const sections = orderedSections(layout, topEntries(data ?? [], arrangement, { shell: [], maintenance: false }))
    .filter((sec) => sec.apps.length > 0);
  const byName = new Map((data ?? []).map((a) => [a.name, a]));

  const columns: Column<AppStatus>[] = [
    {
      key: "name",
      header: "App",
      sortValue: (a) => a.name,
      className: `pr-3 ${GUTTER_L}`,
      cell: (a) => (
        <>
          <Link to={paths.app(a.name)} className="font-medium text-ink hover:underline">
            {a.name}
          </Link>
          {a.updateAvailable && (
            <span className="ml-2 rounded-full bg-accent/10 px-2 py-px text-[11px] font-medium text-accent">
              Update
            </span>
          )}
          {(a.openErrors ?? 0) > 0 && (
            <Link
              to={paths.app(a.name, "errors")}
              className="ml-2 rounded-full bg-warn/10 px-1.5 py-0.5 text-[10px] font-medium text-warn hover:bg-warn/10"
            >
              {a.openErrors} error{a.openErrors === 1 ? "" : "s"}
            </Link>
          )}
          {a.restorePending && (
            <span className="ml-2 rounded-full bg-warn/10 px-1.5 py-0.5 text-[10px] font-medium text-warn">
              restore staged
            </span>
          )}
          {/* What it runs on. Each has a row of its own only for someone
              who asked to see dependencies; here is where it is found. */}
          {(a.dependencies ?? []).map((d) => {
            const dep = byName.get(d);
            return (
              <Link
                key={d}
                to={paths.app(d)}
                data-row-click="ignore"
                title={`${a.name} depends on ${d}`}
                className="ml-2 inline-flex items-center gap-1.5 rounded-full border border-veil-edge px-1.5 py-px align-middle text-[11px] text-ink-muted hover:text-ink"
              >
                {dep && <StateDot app={dep} />}
                {d}
              </Link>
            );
          })}
        </>
      ),
    },
    {
      key: "state",
      header: "Status",
      // Ties keep the server's order, which is by name.
      sortValue: stateRank,
      cell: (a) =>
        a.deploying ? (
          <span className="flex items-center gap-1.5 text-xs font-medium text-accent">
            <span className="inline-block h-2.5 w-2.5 animate-spin rounded-full border border-accent/30 border-t-transparent" />
            deploying
          </span>
        ) : (
          <StateLabel state={a.state} healthy={a.healthy} />
        ),
    },
    {
      key: "image",
      header: "Image",
      sortValue: (a) => a.image ?? "",
      hideBelow: "3xl",
      className: "max-w-48 truncate whitespace-nowrap text-xs text-ink-muted",
      cell: (a) => a.image || "—",
    },
    // Unmeasured rows sort as zero rather than jumping around: they carry no
    // figure to rank. A running app with no reading yet is "…", not 0% — the
    // sampler simply hasn't got to it.
    {
      key: "cpu",
      header: "CPU",
      numeric: true,
      sortValue: (a) => a.cpuPercent ?? 0,
      className: "text-ink-muted",
      cell: (a) => (a.state !== "running" ? "—" : a.cpuPercent === undefined ? "…" : `${a.cpuPercent.toFixed(1)}%`),
    },
    {
      key: "mem",
      header: "Mem",
      numeric: true,
      sortValue: (a) => a.memUsage ?? 0,
      className: "text-ink-muted",
      cell: (a) => (a.state !== "running" ? "—" : a.memUsage === undefined ? "…" : `${(a.memUsage / 1024 / 1024).toFixed(0)} MB`),
    },
    {
      key: "actions",
      header: "",
      srHeader: "Actions",
      className: `pl-3 ${GUTTER_R}`,
      cell: (a) => {
        const busy =
          (action.isPending && action.variables?.name === a.name) ||
          (update.isPending && update.variables === a.name);
        const running = a.state === "running";
        const openURL = appOpenURL(a.hosts?.[0], a.hostPort, namesDown);
        return (
          <div className="flex items-center justify-end gap-1" data-row-click="ignore">
            {a.updateAvailable && !a.deploying && (
              <Button size="sm" variant="info" onClick={() => update.mutate(a.name)} disabled={busy}>
                Update
              </Button>
            )}
            {/* The app page's pair: open it, and stop or start it. Both
                cells stay put whatever the state, so the column never
                shifts; a cell that can't act says why. */}
            <span className="inline-flex divide-x divide-hair rounded-md border border-edge">
              <IconButton
                label={`Open ${a.name}`}
                tooltip={openURL && running ? "Open app" : running ? "No web address" : "Not running"}
                href={openURL && running ? openURL : undefined}
                disabled={!openURL || !running}
                tone="accent"
                edge="start"
              >
                <OpenGlyph />
              </IconButton>
              <IconButton
                label={`${running ? "Stop" : "Start"} ${a.name}`}
                tooltip={a.deploying ? "Deploying…" : a.state === "new" ? "Not deployed yet" : running ? "Stop" : "Start"}
                onClick={() => action.mutate({ name: a.name, action: running ? "stop" : "start" })}
                disabled={busy || a.deploying || a.state === "new"}
                edge="end"
              >
                {busy ? <Spinner size="h-3.5 w-3.5" tone="border-fog-300" /> : running ? <StopGlyph /> : <PlayGlyph />}
              </IconButton>
            </span>
            <Kebab label={`More actions for ${a.name}`}>
              {running && !a.deploying && (
                <DropdownMenuItem onSelect={() => action.mutate({ name: a.name, action: "restart" })}>
                  Restart
                </DropdownMenuItem>
              )}
              {!a.deploying && a.state !== "new" && (
                <DropdownMenuItem onSelect={() => action.mutate({ name: a.name, action: "deploy" })}>
                  Redeploy
                </DropdownMenuItem>
              )}
              {a.state !== "new" && (
                <DropdownMenuItem onSelect={() => backup.mutate(a.name)} disabled={backup.isPending}>
                  Back up now
                </DropdownMenuItem>
              )}
              <DropdownMenuItem onSelect={() => navigate(paths.app(a.name, "logs"))}>Logs</DropdownMenuItem>
            </Kebab>
          </div>
        );
      },
    },
  ];

  return (
    <div className="min-w-0">
      {/* No rule under the title: the column header row carries one right
          below it, and two hairlines a line apart read as a mistake. */}
      <h2 className={`m-0 pb-3 ${GUTTER_L} ${GUTTER_R}`}>
        <SectionHead
          title="Apps"
          right={
            <>
              {/* The kebab menu closes on any click, so a pending label inside it
                  would never be seen — progress reports here, where the success
                  flash already lands. */}
              {backup.isPending ? (
                <span className="text-xs text-ink-muted">Backing up {backup.variables}…</span>
              ) : (
                note && <span className="text-xs text-ink-muted">{note}</span>
              )}
              <Link
                to={paths.newApp}
                className="rounded-md bg-accent px-2.5 py-1 text-xs font-medium text-accent-on hover:bg-accent-hover"
              >
                Add app
              </Link>
            </>
          }
        />
      </h2>

      {phase === "loading" ? (
        <div className={`py-8 text-center ${GUTTER_L} ${GUTTER_R}`}>
          <Loading label="Loading your apps…" className="justify-center" />
        </div>
      ) : phase === "error" ? (
        <div className={`py-4 ${GUTTER_L} ${GUTTER_R}`}>
          <LoadError label="Couldn't load your apps." error={apps.error} onRetry={() => apps.refetch()} />
        </div>
      ) : phase === "empty" ? (
        <div className={`py-8 text-center ${GUTTER_L} ${GUTTER_R}`}>
          <p className="text-ink-muted">No apps yet.</p>
          <p className="mt-1 text-sm text-ink-muted">Add your first app — a container image is all you need.</p>
        </div>
      ) : (
        <>
          {layout.main.length > 0 && (
            <DataTable
              caption="Apps"
              columns={columns}
              rows={layout.main}
              rowKey={(a) => a.name}
              onRowClick={(a) => navigate(paths.app(a.name))}
              inset={false}
              tableClassName="text-cell"
            />
          )}
          {sections.map((sec) => (
            <section key={sec.folder} aria-label={sec.folder} className={layout.main.length > 0 ? "mt-8" : ""}>
              <h2 className={`m-0 pb-3 ${GUTTER_L} ${GUTTER_R}`}>
                <SectionHead title={sec.folder} right={<span className="text-xs text-ink-muted">{sec.apps.length}</span>} />
              </h2>
              <DataTable
                caption={sec.folder}
                columns={columns}
                rows={sec.apps}
                rowKey={(a) => a.name}
                onRowClick={(a) => navigate(paths.app(a.name))}
                inset={false}
                tableClassName="text-cell"
              />
            </section>
          ))}
          {layout.hidden.length > 0 && <HiddenNote hidden={layout.hidden} />}
        </>
      )}

      {apps.isError && data && (
        <div className={`pt-3 ${GUTTER_L} ${GUTTER_R}`}>
          <StaleNote what="these states and figures" />
        </div>
      )}
    </div>
  );
}

// What is installed and not listed, so a short Home never reads as a short
// server: how many, and where that is decided.
function HiddenNote({ hidden }: { hidden: AppStatus[] }) {
  const one = hidden.length === 1;
  return (
    <p className={`pt-4 text-hint text-ink-muted ${GUTTER_L} ${GUTTER_R}`}>
      {hidden.length} more {one ? "app is" : "apps are"} installed and not listed here: {one ? "it is" : "they are"} out
      of your sidebar, or {one ? "serves" : "serve"} another app. Search finds {one ? "it" : "them"}, and{" "}
      <Link to={paths.settings("preferences/sidebar")} className="underline hover:text-ink">
        Sidebar
      </Link>{" "}
      in Settings is where to put {one ? "it" : "them"} back.
    </p>
  );
}

// The row's other actions. fog-ui's dropdown menu: arrow keys walk it,
// Escape or a click away closes it, and focus goes back to the ⋯.
function Kebab({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <DropdownMenu>
      <Hint text="More actions">
        <DropdownMenuTrigger
          aria-label={label}
          className="rounded-md px-1.5 py-1 text-ink-muted hover:bg-fog-800 hover:text-ink data-[state=open]:bg-fog-800 data-[state=open]:text-ink"
        >
          ⋯
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent align="end" className="w-44">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// Status as icon + word, not a bare dot — readable at a glance and it doesn't
// rely on color alone.
function StateLabel({ state, healthy }: { state: string; healthy?: boolean }) {
  const [cls, icon, label] =
    state === "running"
      ? healthy === false
        ? ["text-warn", "⚠", "Unhealthy"]
        : ["text-accent", "✓", "Running"]
      : state === "new"
        ? ["text-ink-muted", "○", "Needs setup"]
        : state === "missing"
          ? ["text-ink-muted", "○", "Missing"]
          : ["text-ink-muted", "○", state ? state[0].toUpperCase() + state.slice(1) : state];
  return (
    <span className={`flex shrink-0 items-center gap-1 text-xs font-medium ${cls}`}>
      <span aria-hidden>{icon}</span>
      {label}
    </span>
  );
}
