// The foot of the sidebar (fog-ui's SidebarDock): the avatar, opening the
// things that are about the person at the keyboard rather than the box —
// appearance, which mode of fog they want, the fogd they are talking to,
// sign out — then the inbox's bell and the settings cog, whose menu lists
// the Settings areas (each with its pages' badges), Updates, and then the
// overview.
// The avatar is the person's own picture and name, from Your profile —
// the same ones every app that signs them in shows — and the head of its
// menu (picture, name, handle) is the link to that page.
//
// The mode switch lives here because it has to be reachable from basic
// mode, which hides everything else: one click to the menu, one to switch.
// Basic mode has no inbox and no Settings, so its dock is the avatar alone.

import { Link, useLocation, useNavigate } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleArrowUp, Info, LogOut, Palette, Shuffle } from "lucide-react";
import { post } from "../api";
import { errorText } from "./Async";
import { useSettingToggle } from "../lib/useSettingToggle";
import { useInboxCounts } from "../lib/useInbox";
import { useSettingsAttention } from "../lib/useSettingsAttention";
import { SETTINGS_AREAS } from "../lib/settings";
import { SettingsBadge } from "./SettingsBadges";
import { useTheme, type ThemePref } from "../theme";
import { paths } from "../lib/paths";
import { versionLabel } from "../lib/format";
import { useErrorLine } from "../lib/useErrorLine";
import { meQuery, systemQuery } from "../queries";
import { SidebarDock } from "../fog-ui/fog/sidebar";
import {
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
} from "../fog-ui/ui/dropdown-menu";
import { useSidebar } from "../fog-ui/ui/sidebar";
import { InboxBellTrigger, InboxPopover } from "./InboxBell";

export default function Dock({ handle, basic }: { handle: string; basic?: boolean }) {
  const { pathname } = useLocation();
  const { setOpenMobile } = useSidebar();
  const counts = useInboxCounts();
  const attention = useSettingsAttention(!basic);
  const closeSheet = () => setOpenMobile(false);
  const me = useQuery(meQuery);

  const dock = (
    <SidebarDock
      user={{
        name: me.data?.displayName || handle,
        detail: `@${handle}`,
        image: me.data?.avatar,
        link: <Link to={paths.profile} onClick={closeSheet} title="Your profile" />,
      }}
      menu={<AccountItems basic={basic} onGo={closeSheet} />}
      notifications={basic ? undefined : { link: <InboxBellTrigger />, unread: counts.unviewed.total }}
      settings={
        basic
          ? undefined
          : {
              link: <Link to={paths.settings()} onClick={closeSheet} />,
              active: pathname.startsWith(paths.settings()),
              attention,
              menu: <SettingsAreaItems pathname={pathname} onGo={closeSheet} />,
            }
      }
    />
  );
  return basic ? dock : <InboxPopover onGo={closeSheet}>{dock}</InboxPopover>;
}

// One item per Settings area; an area opens its first page. The badges
// are its pages' own (apps overdue for a backup under Storage), so the
// menu says which area the cog's dot is about. Updates is the one page
// with an item of its own, the page most often wanted on its own, and
// carries its count itself rather than leaving it on Server.
const UPDATES = "server/updates";

function SettingsAreaItems({ pathname, onGo }: { pathname: string; onGo: () => void }) {
  const updates = paths.settings(UPDATES);
  const onUpdates = pathname === updates || pathname.startsWith(`${updates}/`);
  return (
    <>
      {SETTINGS_AREAS.map((a) => {
        const to = paths.settings(a.id);
        const here = !onUpdates && (pathname === to || pathname.startsWith(`${to}/`));
        return (
          <DropdownMenuItem key={a.id} asChild>
            <Link to={to} onClick={onGo} aria-current={here ? "page" : undefined} className={here ? "font-medium text-accent" : undefined}>
              <span className="min-w-0 flex-1 truncate">{a.label}</span>
              {a.pages
                .filter((p) => `${a.id}/${p.id}` !== UPDATES)
                .map((p) => (
                  <SettingsBadge key={p.id} to={`${a.id}/${p.id}`} />
                ))}
            </Link>
          </DropdownMenuItem>
        );
      })}
      <DropdownMenuSeparator />
      <DropdownMenuItem asChild>
        <Link to={updates} onClick={onGo} aria-current={onUpdates ? "page" : undefined} className={onUpdates ? "font-medium text-accent" : undefined}>
          <CircleArrowUp aria-hidden />
          <span className="min-w-0 flex-1 truncate">Updates</span>
          <SettingsBadge to={UPDATES} />
        </Link>
      </DropdownMenuItem>
    </>
  );
}

function AccountItems({ basic, onGo }: { basic?: boolean; onGo: () => void }) {
  const err = useErrorLine();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { pref, setTheme } = useTheme();
  const system = useQuery({ ...systemQuery, staleTime: 60_000, enabled: !basic });

  // The shell only repaints once the stored mode came back.
  const mode = useSettingToggle("ui_mode", {
    errorLabel: "Couldn't switch modes",
    onSaved: () => {
      onGo();
      navigate(paths.home);
    },
  });

  async function logout() {
    err.clear();
    try {
      await post("/api/auth/logout");
    } catch (e) {
      // The menu stays open and says why — a silent failure here would leave
      // an operator believing they signed out when the session is still live.
      err.set(errorText(e, "Sign-out failed"));
      return;
    }
    await qc.invalidateQueries({ queryKey: meQuery.queryKey });
    navigate(paths.login);
  }

  const d = system.data;
  return (
    <>
      <DropdownMenuLabel className="text-xs font-normal text-ink-muted">Appearance</DropdownMenuLabel>
      <DropdownMenuRadioGroup value={pref} onValueChange={(p) => setTheme(p as ThemePref)}>
        {(["system", "light", "dark", "contrast"] as ThemePref[]).map((p) => (
          <DropdownMenuRadioItem key={p} value={p} className="capitalize">
            {p}
          </DropdownMenuRadioItem>
        ))}
      </DropdownMenuRadioGroup>
      {/* The palettes live on their own page; basic mode has no Settings. */}
      {!basic && (
        <DropdownMenuItem asChild>
          <Link to={paths.settings("preferences/appearance")} onClick={onGo}>
            <Palette aria-hidden />
            Themes…
          </Link>
        </DropdownMenuItem>
      )}
      <DropdownMenuSeparator />
      {/* No claim about the current mode until the settings arrive. */}
      {mode.value !== undefined && (
        <DropdownMenuItem
          // Stays open while the switch saves, and to say why if it fails.
          onSelect={(e) => {
            e.preventDefault();
            err.clear();
            mode.set(basic ? "advanced" : "basic");
          }}
          disabled={mode.isPending}
          title={
            basic
              ? "Bring back the dashboard, inbox, and every setting"
              : "Reduce fog to an app list with stop, restart, update, and open"
          }
        >
          <Shuffle aria-hidden />
          {mode.isPending ? "Switching…" : basic ? "Switch to advanced mode" : "Switch to basic mode"}
        </DropdownMenuItem>
      )}
      {/* The host facts that used to sit at the foot of the sidebar.
          Shown only once the data exists — a line that says "fogd …" must
          be quoting the server. */}
      {d && (
        <DropdownMenuItem asChild title={`state in ${d.dataDir}`}>
          <Link to={paths.settings("server/about")} onClick={onGo}>
            <Info aria-hidden />
            <span className="text-xs text-ink-muted">
              fogd {versionLabel(d.version)} · {d.os}/{d.arch}
              {d.docker.available && d.docker.version ? ` · Docker ${d.docker.version.Version}` : ""}
            </span>
          </Link>
        </DropdownMenuItem>
      )}
      <DropdownMenuSeparator />
      <DropdownMenuItem
        onSelect={(e) => {
          e.preventDefault();
          void logout();
        }}
      >
        <LogOut aria-hidden />
        Sign out
      </DropdownMenuItem>
      {(err.error || mode.error) && <p className="px-2 py-1.5 text-xs text-warn">{err.error || mode.error}</p>}
    </>
  );
}
