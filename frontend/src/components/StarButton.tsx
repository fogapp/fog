// Stars an app: an outline until clicked, then filled. Starred apps lead the
// sidebar's app list, and stay in view when the list is folded.

import { Star } from "lucide-react";
import { useStar } from "../lib/useStarredApps";
import { Hint } from "@/fog-ui/fog/hint";

export default function StarButton({ app }: { app: string }) {
  const [starred, toggle] = useStar(app);
  const label = starred ? "Unstar app" : "Star app";
  return (
    <Hint text={label}>
      <button
        type="button"
        onClick={toggle}
        aria-pressed={starred}
        aria-label={label}
        className={`inline-flex size-7 items-center justify-center rounded-md transition-colors hover:bg-hover ${
          starred ? "text-star" : "text-ink-muted hover:text-ink"
        }`}
      >
        <Star className="size-4" fill={starred ? "currentColor" : "none"} aria-hidden />
      </button>
    </Hint>
  );
}
