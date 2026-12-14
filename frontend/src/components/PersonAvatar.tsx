// A person's face: their picture when they set one, else their initials.
// The same circle on the profile page, the "Continue as" page and fog's own
// dock, so a person recognises themselves in every one.

import { Avatar, AvatarFallback, AvatarImage } from "@/fog-ui/ui/avatar";

/** Up to two initials from a name, as fog-ui's dock draws them. */
export function initials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  const first = words[0]?.[0] ?? "?";
  const last = words.length > 1 ? (words[words.length - 1]?.[0] ?? "") : "";
  return (first + last).toUpperCase();
}

export default function PersonAvatar({ name, avatar, className = "size-8", text = "text-xs" }: {
  name: string;
  avatar?: string;
  className?: string;
  // The initials' size, matched to the circle's.
  text?: string;
}) {
  return (
    <Avatar className={className}>
      {avatar ? <AvatarImage src={avatar} alt="" /> : null}
      <AvatarFallback className={`bg-accent/15 font-medium text-accent ${text}`}>{initials(name)}</AvatarFallback>
    </Avatar>
  );
}
