// The source heads the Version group: the forge's mark, the repository as
// owner/repo, and the branch Fog deploys — the mark and the name link to
// the branch's tree on the host's web UI, since that is what a person
// wants when they think "where is this app's code". A repo that is a path
// on the server has no page to open and is shown as the path. An image app
// gets the same line pointing at its upstream project, when the catalog or
// the image name says where that is.

import type { ReactNode } from "react";
import type { AppDetail as AppDetailT } from "../../api";
import ProviderIcon from "../../components/ProviderIcon";
import { imageProjectLink, PROVIDER_NAMES, repoLink, type RepoLink } from "../../lib/gitProvider";
import { useCatalogEntry } from "../../lib/useAppData";

// Where the app's code lives, or null when fog can't say.
function useSourceLink(name: string, detail: AppDetailT): { link: RepoLink | null; shown: boolean } {
  const { entry } = useCatalogEntry(name);
  const src = detail.spec.source;
  if (src.type === "git") return { link: src.repo ? repoLink(src.repo, src.branch) : null, shown: !!src.repo };
  const link = imageProjectLink(src.image ?? "", entry?.projectUrl);
  return { link, shown: !!link };
}

// The source, as the head of the Version group: the forge's mark and the
// repository, each a link to it, over the host and the branch. Nothing when
// there is nothing to point at.
export function SourceLine({ name, detail }: { name: string; detail: AppDetailT }) {
  const src = detail.spec.source;
  const { link, shown } = useSourceLink(name, detail);
  if (!shown) return null;
  const isGit = src.type === "git";
  const branch = src.branch || "default branch";

  if (!link) {
    return <div className="mb-3 break-all font-mono text-hint text-ink-muted">{src.repo}</div>;
  }
  const linked = (cls: string, children: ReactNode, label?: string) =>
    link.url ? (
      <a href={link.url} target="_blank" rel="noreferrer" aria-label={label} className={cls}>{children}</a>
    ) : (
      <span className={cls}>{children}</span>
    );
  return (
    <div className="mb-3 flex items-center gap-3">
      {linked(
        "flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-veil-edge bg-veil text-ink transition-colors hover:text-accent",
        <ProviderIcon provider={link.provider} />,
        `Open ${link.path}`,
      )}
      <span className="min-w-0">
        {linked(
          "block truncate font-mono text-cell text-ink transition-colors hover:text-accent",
          <span title={link.path}>{link.path}</span>,
        )}
        <span className="block truncate text-hint text-ink-muted">
          {PROVIDER_NAMES[link.provider]}{link.host ? ` · ${link.host}` : ""} · {isGit ? <span className="font-mono">{branch}</span> : "upstream project"}
        </span>
      </span>
    </div>
  );
}
