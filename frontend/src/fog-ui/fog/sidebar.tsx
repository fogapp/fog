// fog's sidebar standard (SIDEBAR.md): the header every fog app's sidebar
// opens with and the dock it closes with. Built on shadcn's sidebar; owned by
// fog-ui, not upstream.
import { cloneElement, type ReactElement, type ReactNode } from "react"
import { cn } from "cn"
import { BellIcon, LogOutIcon, MenuIcon, PanelLeftIcon, SettingsIcon, XIcon } from "lucide-react"
import { Avatar, AvatarFallback, AvatarImage } from "@/fog-ui/ui/avatar"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/fog-ui/ui/dropdown-menu"
import { SidebarFooter, SidebarHeader, useSidebar } from "@/fog-ui/ui/sidebar"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/fog-ui/ui/tooltip"

/** An element the sidebar fills in: the app's router link (or a button). */
type Slot = ReactElement<{ className?: string; children?: ReactNode; "aria-label"?: string }>

/** The icon buttons in the header and dock: one size, one hover. */
const ICON_BUTTON =
  "relative inline-flex size-8 shrink-0 items-center justify-center rounded-md text-sidebar-foreground/70 outline-hidden ring-sidebar-ring transition-colors hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 data-[active=true]:bg-sidebar-accent data-[active=true]:text-sidebar-accent-foreground [&>svg]:size-4"

/**
 * The top of the sidebar: the app's mark and name, linking home, with the
 * collapse button at the right, and a divider under it. Nothing goes under
 * the name. Collapsed to icons, the mark alone shows, and becomes the
 * expand button; in the phone's sheet the button is an ✕ that closes the sheet.
 */
export function SidebarBrand({
  mark,
  name,
  link = <a href="/" />,
}: {
  /** The app's icon, about 24px. */
  mark: ReactNode
  name: string
  /** Where the name goes: the app's router link to its home. */
  link?: Slot
}) {
  const { state, isMobile, toggleSidebar } = useSidebar()
  const collapsed = state === "collapsed" && !isMobile

  return (
    <SidebarHeader
      data-fog="sidebar-brand"
      className="h-12 flex-row items-center gap-1 border-b border-sidebar-border py-0 group-data-[collapsible=icon]:justify-center"
    >
      {collapsed ? (
        <button
          type="button"
          aria-label="Expand sidebar"
          onClick={toggleSidebar}
          className={cn(ICON_BUTTON, "group/expand text-sidebar-foreground")}
        >
          <span className="flex size-6 items-center justify-center group-hover/expand:hidden group-focus-visible/expand:hidden">
            {mark}
          </span>
          <PanelLeftIcon aria-hidden className="hidden group-hover/expand:block group-focus-visible/expand:block" />
        </button>
      ) : (
        <>
          {cloneElement(link, {
            className: cn(
              "flex min-w-0 flex-1 items-center gap-2 rounded-md p-1 text-sidebar-foreground outline-hidden ring-sidebar-ring focus-visible:ring-2",
              link.props.className
            ),
            children: (
              <>
                <span className="flex size-6 shrink-0 items-center justify-center">{mark}</span>
                <span className="truncate text-base font-semibold">{name}</span>
              </>
            ),
          })}
          <button
            type="button"
            aria-label={isMobile ? "Close navigation" : "Collapse sidebar"}
            title={isMobile ? undefined : "Collapse sidebar (⌘B)"}
            onClick={toggleSidebar}
            className={ICON_BUTTON}
          >
            {isMobile ? <XIcon aria-hidden /> : <PanelLeftIcon aria-hidden />}
          </button>
        </>
      )}
    </SidebarHeader>
  )
}

/**
 * The bar across the top of the page on a phone, where the sidebar is a
 * sheet: the app's mark and name at the left, linking home, and the
 * hamburger that opens the sheet at the right. Hidden from 768px up.
 */
export function SidebarMobileBar({
  mark,
  name,
  link = <a href="/" />,
}: {
  mark: ReactNode
  name: string
  link?: Slot
}) {
  const { setOpenMobile } = useSidebar()
  return (
    <header
      data-fog="sidebar-mobile-bar"
      className="flex h-12 shrink-0 items-center gap-2 border-b border-sidebar-border bg-sidebar px-2 text-sidebar-foreground md:hidden"
    >
      {cloneElement(link, {
        className: cn(
          "flex min-w-0 items-center gap-2 rounded-md p-1 outline-hidden ring-sidebar-ring focus-visible:ring-2",
          link.props.className
        ),
        children: (
          <>
            <span className="flex size-6 shrink-0 items-center justify-center">{mark}</span>
            <span className="truncate text-base font-semibold">{name}</span>
          </>
        ),
      })}
      <button
        type="button"
        aria-label="Open navigation"
        onClick={() => setOpenMobile(true)}
        className={cn(ICON_BUTTON, "ml-auto")}
      >
        <MenuIcon aria-hidden />
      </button>
    </header>
  )
}

/** Up to two initials from a name, for an avatar with no picture. */
function initials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean)
  const first = words[0]?.[0] ?? "?"
  const last = words.length > 1 ? (words[words.length - 1]?.[0] ?? "") : ""
  return (first + last).toUpperCase()
}

type DockUser = { name: string; detail?: string; image?: string; avatar?: ReactNode; link?: Slot }

/** The member's face: the app's own avatar, or their picture, or their initials. */
function UserFace({ user }: { user: DockUser }) {
  return (
    user.avatar ?? (
      <Avatar className="size-7">
        {user.image ? <AvatarImage src={user.image} alt="" /> : null}
        <AvatarFallback className="bg-sidebar-accent text-xs font-medium text-sidebar-accent-foreground">
          {initials(user.name)}
        </AvatarFallback>
      </Avatar>
    )
  )
}

function DockButton({
  label,
  slot,
  active,
  children,
}: {
  label: string
  slot: Slot
  active?: boolean
  children: ReactNode
}) {
  const { state, isMobile } = useSidebar()
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        {cloneElement(slot, {
          "aria-label": label,
          className: cn(ICON_BUTTON, slot.props.className),
          "data-active": active ? "true" : undefined,
          children,
        } as Partial<Slot["props"]>)}
      </TooltipTrigger>
      <TooltipContent side={state === "collapsed" && !isMobile ? "right" : "top"}>{label}</TooltipContent>
    </Tooltip>
  )
}

function SettingsCog({
  link,
  active,
  attention,
  menu,
  side,
}: {
  link: Slot
  active?: boolean
  attention?: string
  menu?: ReactNode
  side: "right" | "top"
}) {
  const label = attention ? `Settings: ${attention}` : "Settings"
  const face = (
    <>
      <SettingsIcon aria-hidden />
      {attention ? (
        <span aria-hidden className="absolute top-1 right-1 size-2 rounded-full bg-sidebar-primary ring-2 ring-sidebar" />
      ) : null}
    </>
  )
  if (!menu) {
    return (
      <DockButton label={label} slot={link} active={active}>
        {face}
      </DockButton>
    )
  }
  return (
    <DropdownMenu>
      <Tooltip>
        <TooltipTrigger asChild>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={label}
              className={ICON_BUTTON}
              data-active={active ? "true" : undefined}
            >
              {face}
            </button>
          </DropdownMenuTrigger>
        </TooltipTrigger>
        <TooltipContent side={side}>{label}</TooltipContent>
      </Tooltip>
      {/* Above the cog the menu grows rightward from it, toward the page;
          beside it (folded to icons) it grows upward from the cog's foot. */}
      <DropdownMenuContent side={side} align={side === "top" ? "start" : "end"} className="min-w-56">
        <DropdownMenuLabel className="text-xs font-normal text-muted-foreground">Settings</DropdownMenuLabel>
        {menu}
        <DropdownMenuSeparator />
        <DropdownMenuItem asChild>
          {cloneElement(link, {
            children: (
              <>
                <SettingsIcon aria-hidden />
                All settings
              </>
            ),
          } as Partial<Slot["props"]>)}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/**
 * The foot of the sidebar: one compact row of icons, the member's avatar
 * (their account menu) at the left, then notifications and settings at the
 * right. Collapsed to icons, the row stands up as a column, avatar at the
 * bottom. Anything else an app had in its footer (theme, sign out, its
 * version) goes in the avatar's menu.
 */
export function SidebarDock({
  user,
  menu,
  onSignOut,
  notifications,
  settings,
}: {
  /**
   * Whose dock it is. `avatar` replaces the picture-or-initials circle with
   * the app's own (a profile's face, say), drawn at size-7. With `link`
   * (the app's router link to the member's profile) the head of the menu
   * is that link: their face, name and detail, one item to click.
   */
  user: DockUser
  /** The app's own account-menu items (DropdownMenuItem), above Sign out. */
  menu?: ReactNode
  onSignOut?: () => void
  /** The bell, for an app with notifications: what it opens, and how many are unread. */
  notifications?: { link: Slot; unread?: number; active?: boolean }
  /**
   * The cog: a link to the app's settings. `attention` says what in them
   * wants a look (an app's backups overdue, say): the cog wears a dot and
   * names the reason. With `menu` (DropdownMenuItems, one per section of
   * the app's settings) the cog opens a menu instead: the sections, then
   * `link` as its last item, "All settings", the overview.
   */
  settings?: { link: Slot; active?: boolean; attention?: string; menu?: ReactNode }
}) {
  const { state, isMobile } = useSidebar()
  const collapsed = state === "collapsed" && !isMobile
  const unread = notifications?.unread ?? 0

  return (
    <SidebarFooter data-fog="sidebar-dock" className="border-t border-sidebar-border">
      <div className="flex items-center gap-1 group-data-[collapsible=icon]:flex-col-reverse">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button type="button" aria-label={`Account: ${user.name}`} className={ICON_BUTTON}>
              <UserFace user={user} />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent side={collapsed ? "right" : "top"} align="start" className="min-w-56">
            {user.link ? (
              <DropdownMenuItem asChild>
                {cloneElement(user.link, {
                  children: (
                    <>
                      <span className="shrink-0">
                        <UserFace user={user} />
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-sm font-medium">{user.name}</span>
                        {user.detail ? (
                          <span className="block truncate text-xs text-muted-foreground">{user.detail}</span>
                        ) : null}
                      </span>
                    </>
                  ),
                } as Partial<Slot["props"]>)}
              </DropdownMenuItem>
            ) : (
              <DropdownMenuLabel className="font-normal">
                <p className="truncate text-sm font-medium">{user.name}</p>
                {user.detail ? <p className="truncate text-xs text-muted-foreground">{user.detail}</p> : null}
              </DropdownMenuLabel>
            )}
            {menu ? (
              <>
                <DropdownMenuSeparator />
                {menu}
              </>
            ) : null}
            {onSignOut ? (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={onSignOut}>
                  <LogOutIcon aria-hidden />
                  Sign out
                </DropdownMenuItem>
              </>
            ) : null}
          </DropdownMenuContent>
        </DropdownMenu>

        <span className="flex-1 group-data-[collapsible=icon]:hidden" />

        {notifications ? (
          <DockButton
            label={unread > 0 ? `Notifications, ${unread} unread` : "Notifications"}
            slot={notifications.link}
            active={notifications.active}
          >
            <BellIcon aria-hidden />
            {unread > 0 ? (
              <span className="absolute top-0.5 right-0.5 min-w-4 rounded-full bg-sidebar-primary px-1 text-center text-[0.625rem] leading-4 font-medium text-sidebar-primary-foreground">
                {unread > 99 ? "99+" : unread}
              </span>
            ) : null}
          </DockButton>
        ) : null}
        {settings ? <SettingsCog {...settings} side={collapsed ? "right" : "top"} /> : null}
      </div>
    </SidebarFooter>
  )
}
