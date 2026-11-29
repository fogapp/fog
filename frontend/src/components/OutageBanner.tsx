import { Link } from "react-router-dom";
import { WifiOff } from "lucide-react";
import { openedByAddress, sinceLabel, useConnectivity } from "../lib/connectivity";
import { paths } from "../lib/paths";

// One band, on every page, for the one fact that explains a dozen symptoms:
// the Internet is down. It says what still works and where the list of what
// is waiting lives, and it goes away by itself.
// A member is told what it means for them and nothing about fog's upkeep;
// the Inbox, where the list of what is waiting lives, is the operator's.
export default function OutageBanner({ className = "", member = false }: { className?: string; member?: boolean }) {
  const c = useConnectivity();
  if (!c || c.state === "online") return null;
  // Catching up and a failing resolver are the operator's to know about.
  if (member && c.state !== "offline") return null;

  const since = sinceLabel(c.since);
  let text: React.ReactNode;
  if (c.state === "offline") {
    text = (
      <>
        <strong className="font-medium">The Internet has been unreachable{since && ` since ${since}`}.</strong>{" "}
        {member
          ? "The apps in the house keep working, and an app that needs the Internet itself may not."
          : "Everything in the house keeps working. Updates, offsite backups and phone notifications are waiting, and fog catches up on its own."}
        {openedByAddress() && (
          <>
            {" "}
            {member
              ? "An app's address may not open on this device until the Internet returns."
              : "App names under your domain may not open on this device until it returns; apps with a direct port open by address from their Open button."}
          </>
        )}
      </>
    );
  } else if (c.state === "catching-up") {
    text = (
      <>
        <strong className="font-medium">The Internet is back.</strong> Fog is catching up on what waited
        {since && ` since ${since}`}.
      </>
    );
  } else {
    text = (
      <>
        <strong className="font-medium">This server can't look up names on the Internet.</strong> The connection is up,
        but anything reached by name is failing. Check the DNS server this machine uses.
      </>
    );
  }

  return (
    <div role="status" className={`flex items-start gap-2.5 border-b border-warn/30 bg-warn/10 py-2 text-sm text-ink ${className}`}>
      <WifiOff className="mt-0.5 size-4 shrink-0 text-warn" aria-hidden />
      <p className="min-w-0 leading-relaxed">
        {text}{" "}
        {c.state !== "catching-up" && !member && (
          <Link to={paths.inbox()} className="whitespace-nowrap text-ink-muted underline hover:text-ink">
            What's waiting
          </Link>
        )}
      </p>
    </div>
  );
}
