// Manuals (docs/docs-contract.md): fog's own docs and each app's, as
// /api/docs serves them to whoever is signed in.

import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { get } from "../api";

export type DocsAudience = "member" | "admin" | "operator";

export interface DocsPageSummary {
  path: string;
  title: string;
  summary: string;
  audience: DocsAudience;
}

export interface DocsSource {
  /** "fog", or an app's name. */
  source: string;
  title: string;
  /** The app's address: where its pages' links to screens lead. */
  url?: string;
  /** What the pages were read from: the deployed commit, or fog's version. */
  commit: string;
  /** The app wrote a manual; without one, its pages are fog's reference alone. */
  authored: boolean;
  pages: DocsPageSummary[];
  /** What's wrong with the manual, for the operator. */
  problems?: string[];
  /** The manual's grade (fog-docs/1), for the operator; absent without one. */
  grade?: DocsGrade;
}

export type DocsLevel = "none" | "bronze" | "silver" | "gold";

export interface DocsGrade {
  level: DocsLevel;
  findings?: { level: Exclude<DocsLevel, "none">; text: string }[];
}

export const LEVEL_LABEL: Record<DocsLevel, string> = {
  none: "Below bronze",
  bronze: "Bronze",
  silver: "Silver",
  gold: "Gold",
};

export interface DocsPage extends DocsPageSummary {
  routes?: string[];
  body: string;
  truncated?: boolean;
}

export interface DocsHit {
  source: string;
  path: string;
  title: string;
  summary: string;
  heading?: string;
  anchor?: string;
  snippet: string;
}

export const FOG_SOURCE = "fog";

const docsKey = ["docs"] as const;

export function useDocsIndex() {
  return useQuery({
    queryKey: [...docsKey, "index"],
    queryFn: () => get<{ sources: DocsSource[] }>("/api/docs"),
    select: (d) => d.sources,
  });
}

export function useDocsPage(source: string, path: string) {
  return useQuery({
    queryKey: [...docsKey, "page", source, path],
    queryFn: () => get<{ source: DocsSource; page: DocsPage }>(
      `/api/docs/${encodeURIComponent(source)}/${path.split("/").map(encodeURIComponent).join("/")}`,
    ),
    enabled: !!source && !!path,
  });
}

export function useDocsSearch(q: string, source?: string) {
  const query = q.trim();
  return useQuery({
    queryKey: [...docsKey, "search", query, source ?? ""],
    queryFn: () => get<{ hits: DocsHit[] }>(
      `/api/docs/search?${new URLSearchParams({ q: query, ...(source ? { source } : {}) })}`,
    ),
    select: (d) => d.hits,
    enabled: query.length > 1,
    placeholderData: keepPreviousData,
  });
}

/** The Docs page for a manual's page: /docs/stream/tasks/add-a-library#… */
export function docsPath(source?: string, page?: string, anchor?: string): string {
  if (!source) return "/docs";
  return `/docs/${encodeURIComponent(source)}${page ? `/${page.split("/").map(encodeURIComponent).join("/")}` : ""}${anchor ? `#${anchor}` : ""}`;
}

/** A heading's anchor, as the contract defines it (manual.Anchor). */
export function anchorOf(heading: string): string {
  return heading
    .toLowerCase()
    .replace(/['’]/g, "")
    .replace(/[^\p{L}\p{N}]+/gu, "-")
    .replace(/^-+|-+$/g, "");
}

export type ResolvedLink =
  | { kind: "page"; to: string }
  | { kind: "external"; href: string };

/**
 * Where a link on a manual's page leads. Another page of the manual opens
 * here; a path from the root is a screen of the app, at its address; the
 * rest is the web. fog's own docs name each other by file, and name paths
 * of fog itself that aren't screens, so a root path on fog's pages is left
 * as it is.
 */
export function resolveDocLink(source: DocsSource, from: string, href: string): ResolvedLink {
  // Another manual's page: fog-docs:<source>/<page>[.md][#anchor]
  // (docs/docs-contract.md, "Linking to fog's pages").
  const other = /^fog-docs:([a-z0-9][a-z0-9-]*)\/([^#]+?)(?:\.md)?(?:#(.*))?$/i.exec(href);
  if (other) return { kind: "page", to: docsPath(other[1], other[2], other[3] || undefined) };
  if (/^[a-z][a-z0-9+.-]*:/i.test(href)) return { kind: "external", href };
  if (href.startsWith("/")) {
    return { kind: "external", href: source.url ? source.url + href : href };
  }
  const [file, anchor] = splitAnchor(href);
  if (!file) return { kind: "page", to: docsPath(source.source, from, anchor) };
  if (!/\.md$/i.test(file)) return { kind: "external", href };
  const dir = from.includes("/") ? from.slice(0, from.lastIndexOf("/")) : "";
  // fog's docs link to each other as docs/x.md as often as x.md.
  const rel = source.source === FOG_SOURCE ? file.replace(/^docs\//, "") : file;
  return { kind: "page", to: docsPath(source.source, joinPath(dir, rel.replace(/\.md$/i, "")), anchor) };
}

function splitAnchor(href: string): [string, string | undefined] {
  const i = href.indexOf("#");
  return i < 0 ? [href, undefined] : [href.slice(0, i), href.slice(i + 1) || undefined];
}

function joinPath(dir: string, rel: string): string {
  const parts = dir ? dir.split("/") : [];
  for (const seg of rel.split("/")) {
    if (seg === "..") parts.pop();
    else if (seg && seg !== ".") parts.push(seg);
  }
  return parts.join("/");
}

/** A manual's pages, grouped as the contract lays a manual out. */
export function groupPages(pages: DocsPageSummary[]): { label: string; pages: DocsPageSummary[] }[] {
  const groups: { label: string; test: (p: string) => boolean }[] = [
    { label: "", test: (p) => p === "overview" },
    { label: "Tasks", test: (p) => p.startsWith("tasks/") },
    { label: "How it works", test: (p) => p.startsWith("concepts/") },
    { label: "", test: (p) => p === "troubleshooting" },
    { label: "Troubleshooting", test: (p) => p.startsWith("troubleshooting/") },
    { label: "Reference", test: (p) => p.startsWith("reference/") },
  ];
  const out = groups.map((g) => ({ label: g.label, pages: pages.filter((p) => g.test(p.path)) }));
  const rest = pages.filter((p) => !groups.some((g) => g.test(p.path)));
  return [...out, { label: "", pages: rest }].filter((g) => g.pages.length > 0);
}

export const AUDIENCE_LABEL: Record<DocsAudience, string> = {
  member: "Everyone",
  admin: "The app's admins",
  operator: "Whoever runs the server",
};
