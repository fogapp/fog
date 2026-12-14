// Settings › Preferences › Sidebar: your sidebar, laid out to be rearranged.
// Everything below Home can be moved, taken out, and put back; apps go in
// folders you make, rename and remove. It is yours — kept on your account,
// so it follows you to every browser and leaves everyone else's fog as
// they had it — and Home lists its apps the same way. Each change applies
// as it is made; the sidebar beside this page is the preview.
//
// The page is the sidebar's own shape: its entries top to bottom, the Apps
// list and each folder open with their apps inside, then what is not in
// the sidebar, each with the way back in. Rows drag (an entry among the
// entries, an app within and between the Apps list and folders), and every
// drag has buttons that do the same — up, down, move to — because a drag
// is no use from a keyboard or a phone. What an edit does to the saved
// arrangement is lib/arrangement.ts; this file is only the hands.

import { useState, type DragEvent, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowDown, ArrowUp, BookOpen, Check, EyeOff, Folder, FolderClosed, FolderInput, FolderPlus, GripVertical, House,
  Inbox, LayoutGrid, Network, Pencil, Plus, Trash2, Wrench, X, type LucideIcon,
} from "lucide-react";
import type { AppStatus } from "../../api";
import { LoadError, Loading, errorText } from "../../components/Async";
import Button, { buttonClass } from "../../components/Button";
import { control } from "../../components/Field";
import { Section } from "../../components/Section";
import { StateDot } from "../../components/StateBadge";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/fog-ui/ui/dropdown-menu";
import { Hint } from "@/fog-ui/fog/hint";
import {
  APPS, UNARRANGED, addFolder, appListed, entryHidden, folderNameProblem, folderNames, folderOfKey,
  isDependency, moveApp, moveEntry, nothingArranged, orderedApps, placeOf, removeFolder, renameFolder, setAppListed,
  setEntryHidden, topEntries, useArrangement, useSaveArrangement, type Arrangement,
} from "../../lib/arrangement";
import { paths } from "../../lib/paths";
import { shellIcon, useShell } from "../../lib/shell";
import { useApps } from "../../lib/useApps";
import { maintenanceSettingsQuery } from "../../queries";
import { SettingsPage } from "./Frame";

// What is being dragged: one of the sidebar's entries, or an app.
type Drag = { entry: string } | { app: string };
// Where it would land: beside a row, or at the end of a list of apps.
type Over = { row: string; after: boolean } | { list: string };

const PAGE_FACE: Record<string, { label: string; icon: LucideIcon }> = {
  inbox: { label: "Inbox", icon: Inbox },
  drive: { label: "Drive", icon: FolderClosed },
  docs: { label: "Docs", icon: BookOpen },
  connect: { label: "Connect", icon: Network },
  maintenance: { label: "Maintenance", icon: Wrench },
};

const ROW = "relative flex h-9 items-center gap-2 px-3 text-sm";

export default function SidebarSettings() {
  const apps = useApps({ staleTime: 15_000 });
  const arr = useArrangement();
  const save = useSaveArrangement();
  const shell = useShell().filter((a) => a.nav);
  const maintenance = useQuery(maintenanceSettingsQuery).data?.enabled ?? false;
  const [drag, setDrag] = useState<Drag | null>(null);
  const [over, setOver] = useState<Over | null>(null);
  const [renaming, setRenaming] = useState<string | null>(null);
  const [resetting, setResetting] = useState(false);

  if (apps.isLoading) {
    return (
      <SettingsPage>
        <Loading label="Loading your sidebar…" />
      </SettingsPage>
    );
  }
  if (!apps.data) {
    return (
      <SettingsPage>
        <LoadError label="Couldn't load your apps." error={apps.error} onRetry={() => apps.refetch()} />
      </SettingsPage>
    );
  }

  const all = apps.data;
  const apply = (next: Arrangement) => save.mutate(next);
  const top = topEntries(all, arr, { shell: shell.map((a) => a.app), maintenance });
  const shownTop = top.filter((k) => !entryHidden(k, arr));
  const hiddenTop = top.filter((k) => entryHidden(k, arr));
  const folders = folderNames(all, arr);
  const ordered = orderedApps(all, arr);
  const listedIn = (folder: string) => ordered.filter((a) => appListed(a, arr) && placeOf(a, arr) === folder);
  const hiddenApps = ordered.filter((a) => !appListed(a, arr));

  const face = (key: string): { label: string; icon: LucideIcon } => {
    const folder = folderOfKey(key);
    if (folder !== undefined) return { label: folder, icon: Folder };
    if (key === APPS) return { label: "Apps", icon: LayoutGrid };
    if (key.startsWith("shell:")) {
      const a = shell.find((x) => x.app === key.slice(6));
      return { label: a?.nav?.label ?? key.slice(6), icon: shellIcon(a?.nav?.icon) };
    }
    return PAGE_FACE[key] ?? { label: key, icon: LayoutGrid };
  };

  // ---- moving ----

  const stepEntry = (key: string, by: -1 | 1) => {
    const i = shownTop.indexOf(key);
    // Down is "before the one after next"; past the end is the end.
    apply(moveEntry(arr, top, key, by < 0 ? shownTop[i - 1] : shownTop[i + 2]));
  };
  const stepApp = (name: string, folder: string, by: -1 | 1) => {
    const list = listedIn(folder).map((a) => a.name);
    const i = list.indexOf(name);
    apply(moveApp(arr, all, name, folder, by < 0 ? list[i - 1] : list[i + 2]));
  };

  const end = () => {
    setDrag(null);
    setOver(null);
  };
  // Which half of the row the pointer is over decides the side it lands on.
  const lowerHalf = (e: DragEvent) => {
    const r = e.currentTarget.getBoundingClientRect();
    return e.clientY > r.top + r.height / 2;
  };
  const entryTarget = (key: string) => ({
    onDragOver: (e: DragEvent) => {
      if (!drag || !("entry" in drag) || drag.entry === key) return;
      e.preventDefault();
      setOver({ row: key, after: lowerHalf(e) });
    },
    onDrop: (e: DragEvent) => {
      if (!drag || !("entry" in drag)) return;
      e.preventDefault();
      const rest = shownTop.filter((k) => k !== drag.entry);
      const i = rest.indexOf(key);
      apply(moveEntry(arr, top, drag.entry, lowerHalf(e) ? rest[i + 1] : key));
      end();
    },
  });
  const appTarget = (name: string, folder: string) => ({
    onDragOver: (e: DragEvent) => {
      if (!drag || !("app" in drag) || drag.app === name) return;
      e.preventDefault();
      e.stopPropagation();
      setOver({ row: `app:${name}`, after: lowerHalf(e) });
    },
    onDrop: (e: DragEvent) => {
      if (!drag || !("app" in drag)) return;
      e.preventDefault();
      e.stopPropagation();
      const rest = listedIn(folder).map((a) => a.name).filter((n) => n !== drag.app);
      const i = rest.indexOf(name);
      apply(moveApp(arr, all, drag.app, folder, lowerHalf(e) ? rest[i + 1] : name));
      end();
    },
  });
  // The Apps list or a folder as a whole: an app dropped on its heading,
  // or below its last app, goes to its end.
  const listTarget = (folder: string) => ({
    onDragOver: (e: DragEvent) => {
      if (!drag || !("app" in drag)) return;
      e.preventDefault();
      setOver({ list: folder });
    },
    onDrop: (e: DragEvent) => {
      if (!drag || !("app" in drag)) return;
      e.preventDefault();
      apply(moveApp(arr, all, drag.app, folder));
      end();
    },
  });
  const line = (row: string) =>
    over && "row" in over && over.row === row ? (
      <span aria-hidden className={`pointer-events-none absolute inset-x-2 h-0.5 rounded bg-accent ${over.after ? "bottom-0" : "top-0"}`} />
    ) : null;

  // ---- rows ----

  const appRow = (a: AppStatus, folder: string, i: number, n: number) => (
    <li
      key={a.name}
      draggable
      onDragStart={(e) => {
        e.stopPropagation();
        e.dataTransfer.effectAllowed = "move";
        setDrag({ app: a.name });
      }}
      onDragEnd={end}
      {...appTarget(a.name, folder)}
      className={`${ROW} pl-9 ${drag && "app" in drag && drag.app === a.name ? "opacity-40" : ""}`}
    >
      {line(`app:${a.name}`)}
      <Grip />
      <StateDot app={a} />
      <Link to={paths.app(a.name)} className="min-w-0 truncate text-ink hover:underline">
        {a.name}
      </Link>
      {isDependency(a) && <span className="shrink-0 text-xs text-ink-faint">for {a.dependencyOf!.join(", ")}</span>}
      <span className="ml-auto flex shrink-0 items-center">
        <Act label={`Move ${a.name} up`} icon={ArrowUp} disabled={i === 0} onClick={() => stepApp(a.name, folder, -1)} />
        <Act label={`Move ${a.name} down`} icon={ArrowDown} disabled={i === n - 1} onClick={() => stepApp(a.name, folder, 1)} />
        <DropdownMenu>
          <Hint text="Move to…">
            <DropdownMenuTrigger aria-label={`Move ${a.name} to…`} className={ACT}>
              <FolderInput className="size-3.5" aria-hidden />
            </DropdownMenuTrigger>
          </Hint>
          <DropdownMenuContent align="end" className="w-48">
            {folder !== "" && <DropdownMenuItem onSelect={() => apply(moveApp(arr, all, a.name, ""))}>Apps</DropdownMenuItem>}
            {folders.filter((f) => f !== folder).map((f) => (
              <DropdownMenuItem key={f} onSelect={() => apply(moveApp(arr, all, a.name, f))}>
                {f}
              </DropdownMenuItem>
            ))}
            {folder === "" && folders.length === 0 && <DropdownMenuItem disabled>No folders yet</DropdownMenuItem>}
          </DropdownMenuContent>
        </DropdownMenu>
        <Act label={`Take ${a.name} out of the sidebar`} icon={EyeOff} onClick={() => apply(setAppListed(arr, a, false))} />
      </span>
    </li>
  );

  const entryRow = (key: string) => {
    const i = shownTop.indexOf(key);
    const { label, icon: Icon } = face(key);
    const folder = folderOfKey(key);
    const holdsApps = key === APPS || folder !== undefined;
    const inside = holdsApps ? listedIn(folder ?? "") : [];
    const dropping = holdsApps && over && "list" in over && over.list === (folder ?? "");
    return (
      <li key={key} {...(holdsApps ? listTarget(folder ?? "") : {})} className={dropping ? "bg-accent/5" : ""}>
        <div
          draggable={renaming !== key}
          onDragStart={(e) => {
            e.dataTransfer.effectAllowed = "move";
            setDrag({ entry: key });
          }}
          onDragEnd={end}
          {...entryTarget(key)}
          className={`${ROW} ${drag && "entry" in drag && drag.entry === key ? "opacity-40" : ""}`}
        >
          {line(key)}
          <Grip />
          <Icon className="size-4 shrink-0 text-ink-muted" aria-hidden />
          {folder !== undefined && renaming === key ? (
            <NameForm
              initial={folder}
              taken={folders.filter((f) => f !== folder)}
              submit="Rename"
              onCancel={() => setRenaming(null)}
              onSubmit={(name) => {
                if (name !== folder) apply(renameFolder(arr, all, top, folder, name));
                setRenaming(null);
              }}
            />
          ) : (
            <>
              <span className="min-w-0 truncate font-medium text-ink">{label}</span>
              {holdsApps && <span className="shrink-0 text-xs tabular-nums text-ink-faint">{inside.length}</span>}
              <span className="ml-auto flex shrink-0 items-center">
                <Act label={`Move ${label} up`} icon={ArrowUp} disabled={i === 0} onClick={() => stepEntry(key, -1)} />
                <Act label={`Move ${label} down`} icon={ArrowDown} disabled={i === shownTop.length - 1} onClick={() => stepEntry(key, 1)} />
                {folder !== undefined && (
                  <>
                    <Act label={`Rename ${label}`} icon={Pencil} onClick={() => setRenaming(key)} />
                    <Act
                      label={inside.length ? `Remove ${label}: its apps go to Apps` : `Remove ${label}`}
                      icon={Trash2}
                      onClick={() => apply(removeFolder(arr, all, folder))}
                    />
                  </>
                )}
                {key === APPS ? (
                  // The Apps list is where a new app lands and the way to add one.
                  <span className="w-7" />
                ) : (
                  <Act label={`Take ${label} out of the sidebar`} icon={EyeOff} onClick={() => apply(setEntryHidden(arr, key, true))} />
                )}
              </span>
            </>
          )}
        </div>
        {holdsApps && (
          <ul aria-label={`Apps in ${label}`}>
            {inside.map((a, j) => appRow(a, folder ?? "", j, inside.length))}
            {inside.length === 0 && (
              <li className="py-2 pl-[60px] pr-3 text-hint text-ink-faint">
                {folder !== undefined ? "Empty. Drag an app here, or use an app's Move to." : "No apps here."}
              </li>
            )}
          </ul>
        )}
      </li>
    );
  };

  const outOfSidebar = hiddenTop.length + hiddenApps.length;

  return (
    <SettingsPage>
      <Section
        id="arrange"
        title="In your sidebar"
        description="Drag a row to move it, or use its arrows. Drag an app into a folder, or onto Apps to take it out of one. Home lists your apps the same way: the Apps list, then each folder."
        actions={
          resetting ? (
            <span className="flex items-center gap-2 text-xs text-ink-muted">
              Put everything back where it started?
              <Button
                size="sm"
                variant="danger"
                onClick={() => {
                  apply(UNARRANGED);
                  setResetting(false);
                }}
              >
                Reset
              </Button>
              <Button size="sm" onClick={() => setResetting(false)}>
                Keep
              </Button>
            </span>
          ) : (
            <Button size="sm" disabled={nothingArranged(arr)} onClick={() => setResetting(true)}>
              Reset
            </Button>
          )
        }
      >
        {save.isError && <p className="text-sm text-warn">{errorText(save.error, "Couldn't save that")}. It has been put back.</p>}
        <ul aria-label="Sidebar" className="max-w-2xl divide-y divide-divider/60 rounded-lg border border-veil-edge bg-veil">
          <li className={`${ROW} text-ink-muted`}>
            <span className="w-4 shrink-0" />
            <House className="size-4 shrink-0" aria-hidden />
            <span className="font-medium">Home</span>
            <span className="ml-auto text-xs text-ink-faint">always first</span>
          </li>
          {shownTop.map(entryRow)}
        </ul>
        <NewFolder taken={folders} onAdd={(name) => apply(addFolder(arr, top, name))} />
        <p className="max-w-2xl text-hint text-ink-muted">
          A folder starts folded in the sidebar and opens with a click. An app you star stays in the Apps list wherever
          it is here, and search (⌘K, and the sidebar's filter) finds every app, in the sidebar or not.
        </p>
      </Section>

      <Section
        id="out"
        title="Not in your sidebar"
        description="What you took out, and the apps that only serve another app (a downloader, a collector), which start here and are listed on the page of the app that needs them."
      >
        {outOfSidebar === 0 ? (
          <p className="max-w-2xl text-sm text-ink-muted">Nothing: everything is in your sidebar.</p>
        ) : (
          <ul aria-label="Not in your sidebar" className="max-w-2xl divide-y divide-divider/60 rounded-lg border border-veil-edge bg-veil">
            {hiddenTop.map((key) => {
              const { label, icon: Icon } = face(key);
              const folder = folderOfKey(key);
              const inside = folder !== undefined ? ordered.filter((a) => placeOf(a, arr) === folder) : [];
              return (
                <li key={key} className={ROW}>
                  <Icon className="size-4 shrink-0 text-ink-muted" aria-hidden />
                  <span className="shrink-0 font-medium text-ink">{label}</span>
                  {folder !== undefined && (
                    <span className="min-w-0 truncate text-xs text-ink-faint">
                      {inside.length ? inside.map((a) => a.name).join(", ") : "empty"}
                    </span>
                  )}
                  <span className="ml-auto flex shrink-0 items-center gap-1">
                    {folder !== undefined && (
                      <Act
                        label={inside.length ? `Remove ${label}: its apps go to Apps` : `Remove ${label}`}
                        icon={Trash2}
                        onClick={() => apply(removeFolder(arr, all, folder))}
                      />
                    )}
                    <AddBack label={label} onClick={() => apply(setEntryHidden(arr, key, false))} />
                  </span>
                </li>
              );
            })}
            {hiddenApps.map((a) => {
              const folder = placeOf(a, arr);
              return (
                <li key={a.name} className={ROW}>
                  <span className="flex size-4 shrink-0 items-center justify-center">
                    <StateDot app={a} />
                  </span>
                  <Link to={paths.app(a.name)} className="min-w-0 truncate text-ink hover:underline">
                    {a.name}
                  </Link>
                  <span className="min-w-0 truncate text-xs text-ink-faint">
                    {[isDependency(a) && `for ${a.dependencyOf!.join(", ")}`, folder && `in ${folder}`].filter(Boolean).join(" · ")}
                  </span>
                  <span className="ml-auto shrink-0">
                    <AddBack label={a.name} onClick={() => apply(setAppListed(arr, a, true))} />
                  </span>
                </li>
              );
            })}
          </ul>
        )}
      </Section>
    </SettingsPage>
  );
}

// The square a row's small action takes, on fog's compact ghost button.
const ACT_BOX = "w-6 px-0";
// The menu's trigger is the menu's own element, dressed as the same button.
const ACT = `${buttonClass("ghost", "sm")} ${ACT_BOX}`;

// A row's small action: an icon, named for a screen reader and on hover.
function Act({ label, icon: Icon, disabled, onClick }: { label: string; icon: LucideIcon; disabled?: boolean; onClick: () => void }) {
  return (
    <Hint text={label}>
      <Button variant="ghost" size="sm" aria-label={label} disabled={disabled} onClick={onClick} className={ACT_BOX}>
        <Icon aria-hidden />
      </Button>
    </Hint>
  );
}

function AddBack({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Button size="sm" aria-label={`Add ${label} to the sidebar`} onClick={onClick}>
      <Plus aria-hidden />
      Add
    </Button>
  );
}

function Grip() {
  return <GripVertical className="size-4 shrink-0 cursor-grab text-ink-faint" aria-hidden />;
}

// A folder's name, typed: for a new folder and for renaming one. Enter
// submits, Escape cancels, and a name that can't be used says why.
function NameForm({ initial, taken, submit, onSubmit, onCancel, children }: {
  initial: string;
  taken: string[];
  submit: string;
  onSubmit: (name: string) => void;
  onCancel?: () => void;
  children?: ReactNode;
}) {
  const [name, setName] = useState(initial);
  const [tried, setTried] = useState(false);
  const problem = name.trim() === initial && initial !== "" ? "" : folderNameProblem(name, taken);
  return (
    <form
      className="flex min-w-0 flex-1 flex-wrap items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        setTried(true);
        if (problem) return;
        onSubmit(name.trim());
        if (!onCancel) {
          setName("");
          setTried(false);
        }
      }}
    >
      {children}
      {/* A folder's name is typed in the row it names, where a labelled
          Field's block has no room; the box is Field's own. */}
      {/* eslint-disable-next-line no-restricted-syntax */}
      <input
        autoFocus={!!onCancel}
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => e.key === "Escape" && onCancel?.()}
        maxLength={32}
        placeholder="Folder name"
        aria-label="Folder name"
        aria-invalid={tried && !!problem}
        className={`${control} h-6 w-48 font-sans text-sm`}
      />
      <Button size="sm" type="submit" disabled={!name.trim()}>
        {onCancel ? <Check aria-hidden /> : <FolderPlus aria-hidden />}
        {submit}
      </Button>
      {onCancel && (
        <Button variant="ghost" size="sm" aria-label="Cancel" onClick={onCancel} className={ACT_BOX}>
          <X aria-hidden />
        </Button>
      )}
      {tried && problem && <span className="text-xs text-warn">{problem}</span>}
    </form>
  );
}

function NewFolder({ taken, onAdd }: { taken: string[]; onAdd: (name: string) => void }) {
  return (
    <div className="flex max-w-2xl items-center">
      <NameForm initial="" taken={taken} submit="New folder" onSubmit={onAdd} />
    </div>
  );
}
