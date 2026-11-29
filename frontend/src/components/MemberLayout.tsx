// The shell a household member sees: a home listing the apps they may
// open. A slim bar names the household and the person, and signs out.
// No sidebar — there is no fog to administer from here.

import { Link, Outlet } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { post } from "../api";
import { meQuery, personMeQuery } from "../queries";
import Logo from "./Logo";
import OutageBanner from "./OutageBanner";

export default function MemberLayout({ household, handle }: { household: string; handle: string }) {
  const qc = useQueryClient();

  async function signOut() {
    await post("/api/auth/logout").catch(() => {});
    await qc.invalidateQueries({ queryKey: meQuery.queryKey });
    await qc.invalidateQueries({ queryKey: personMeQuery.queryKey });
  }

  return (
    <div className="min-h-screen">
      <header className="sticky top-0 z-30 flex h-14 items-center gap-3 border-b border-hair bg-fog-950/70 px-4 backdrop-blur sm:px-6">
        <Link to="/home" className="flex items-center gap-3">
          <Logo className="h-5" />
          <span className="text-[15px] font-semibold text-ink">{household}</span>
        </Link>
        <div className="ml-auto flex items-center gap-3 text-sm">
          <span className="font-mono text-xs text-ink-muted">@{handle}</span>
          <button onClick={signOut} className="rounded-md px-2 py-1 text-xs text-ink-muted hover:bg-hover hover:text-ink">
            Sign out
          </button>
        </div>
      </header>
      <OutageBanner className="px-4 sm:px-6" member />
      <main className="min-w-0">
        <Outlet />
      </main>
    </div>
  );
}
