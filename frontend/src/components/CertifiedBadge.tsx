// The checkmark beside an app built to run on top of Fog — Fin, Hub,
// Stream: one that builds from its own Fog repository, as the server
// decides (catalog.Entry.Certified). It rides beside the app's name
// wherever the store shows one.

import { BadgeCheck } from "lucide-react";

const CERTIFIED_LABEL = "Certified — built for Fog";

export default function CertifiedBadge({ className = "size-4" }: { className?: string }) {
  return (
    <span title={CERTIFIED_LABEL} className="inline-flex shrink-0">
      <BadgeCheck role="img" aria-label={CERTIFIED_LABEL} className={`text-certified ${className}`} />
    </span>
  );
}
