import { Suspense, lazy, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { post } from "../api";
import { Link, Navigate, NavLink, useParams } from "react-router-dom";
import { ExternalLink } from "lucide-react";
import PageHeader from "../components/PageHeader";
import { SectionHead, StatusLine } from "../components/Section";
import { FilterInput, controlArea } from "../components/Field";
import Button, { ButtonLink } from "../components/Button";
import { Loading, LoadError } from "../components/Async";
import {
  AUDIENCE_LABEL, FOG_SOURCE, LEVEL_LABEL, docsPath, groupPages, useDocsIndex, useDocsPage, useDocsSearch,
  type DocsGrade, type DocsHit, type DocsSource,
} from "../lib/docs";

const DocBody = lazy(() => import("./docs/DocBody"));

// Docs (docs/docs-contract.md): fog's own pages and the manual of every
// app this person may open, under one search. /docs lists them; a page
// reads at /docs/<source>/<path>. The pages come from the commit each app
// is running, so what they say is what is installed.

export default function Docs() {
  const { source, "*": rest } = useParams();
  if (source) return <DocsReader source={source} path={rest ?? ""} />;
  return <DocsHome />;
}

function DocsHome() {
  const [q, setQ] = useState("");
  const index = useDocsIndex();
  const searching = q.trim().length > 1;

  return (
    <div className="space-y-8">
      <PageHeader title="Docs" actions={<div className="w-72 max-w-full"><FilterInput value={q} onChange={setQ} label="Search the docs" placeholder="Search the docs…" /></div>} />
      {searching ? (
        <SearchResults q={q} sources={index.data ?? []} />
      ) : index.isError ? (
        <LoadError label="Couldn't load the docs." error={index.error} onRetry={() => index.refetch()} />
      ) : !index.data ? (
        <Loading label="Loading the docs…" />
      ) : (
        <Manuals sources={index.data} />
      )}
    </div>
  );
}

// Each manual and its pages: the apps that wrote one first, by name, then
// fog's own, then the apps that have only the reference fog writes.
function Manuals({ sources }: { sources: DocsSource[] }) {
  const written = sources.filter((s) => s.source !== FOG_SOURCE && s.authored);
  const referenceOnly = sources.filter((s) => s.source !== FOG_SOURCE && !s.authored);
  const fog = sources.find((s) => s.source === FOG_SOURCE);
  return (
    <div className="space-y-12">
      {written.map((s) => <ManualCard key={s.source} source={s} />)}
      {fog && <ManualCard source={fog} />}
      {referenceOnly.length > 0 && <ReferenceOnly sources={referenceOnly} />}
    </div>
  );
}

// Apps without a manual of their own: what fog knows about each, a line
// apiece.
function ReferenceOnly({ sources }: { sources: DocsSource[] }) {
  return (
    <section className="space-y-4">
      <SectionHead title="Every other app" description="No manual of its own yet: what fog knows about running it." />
      <ul className="divide-y divide-divider">
        {sources.map((s) => (
          <li key={s.source} className="flex flex-wrap items-baseline gap-x-4 gap-y-1 py-2">
            <Link to={docsPath(s.source, s.pages[0]?.path)} className="w-40 shrink-0 truncate text-sm font-medium text-ink hover:underline">{s.title}</Link>
            {s.pages.map((p) => (
              <Link key={p.path} to={docsPath(s.source, p.path)} className="text-hint text-ink-muted hover:text-ink">{p.title}</Link>
            ))}
          </li>
        ))}
      </ul>
    </section>
  );
}

function ManualCard({ source }: { source: DocsSource }) {
  return (
    <section className="space-y-4">
      <SectionHead
        title={<Link to={docsPath(source.source, source.pages[0]?.path)} className="hover:underline">{source.title}</Link>}
        right={
          <>
            {source.grade && <span className="text-hint text-ink-muted">{LEVEL_LABEL[source.grade.level]}</span>}
            {source.url ? <a href={source.url} target="_blank" rel="noreferrer" className="text-hint text-ink-muted hover:text-ink">Open {source.title}</a> : null}
          </>
        }
      />
      {source.grade && (source.grade.findings?.length ?? 0) > 0 && <Findings grade={source.grade} />}
      <ul className="grid gap-x-8 gap-y-3 sm:grid-cols-2">
        {source.pages.map((p) => (
          <li key={p.path} className="min-w-0">
            <Link to={docsPath(source.source, p.path)} className="text-sm font-medium text-ink hover:underline">{p.title}</Link>
            <p className="line-clamp-2 text-hint text-ink-muted">{p.summary}</p>
          </li>
        ))}
      </ul>
    </section>
  );
}

// What keeps a manual from the next grade, for the operator: graded as
// fog-docs/1 says (and as fog docs-check says in the app's CI), and served
// all the same. Under bronze is a warning; the rest is a way up.
function Findings({ grade }: { grade: DocsGrade }) {
  const [open, setOpen] = useState(false);
  const findings = grade.findings ?? [];
  const next = grade.level === "none" ? "bronze" : grade.level === "bronze" ? "silver" : "gold";
  return (
    <div className="space-y-2">
      <StatusLine tone={grade.level === "none" ? "warn" : "idle"}>
        {findings.length === 1 ? "One thing" : `${findings.length} things`} between it and {next}.{" "}
        <button type="button" onClick={() => setOpen(!open)} className="underline">{open ? "Hide" : "What"}</button>
      </StatusLine>
      {open && (
        <ul className="space-y-1 text-hint text-ink-muted">
          {findings.map((f) => (
            <li key={f.level + f.text}><span className="inline-block w-14 text-ink-faint">{LEVEL_LABEL[f.level]}</span>{f.text}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

function SearchResults({ q, sources, only }: { q: string; sources: DocsSource[]; only?: string }) {
  const hits = useDocsSearch(q, only);
  const titles = new Map(sources.map((s) => [s.source, s.title]));
  if (hits.isError) return <LoadError label="The search didn't go through." error={hits.error} onRetry={() => hits.refetch()} />;
  if (!hits.data) return <Loading label="Searching…" />;
  if (hits.data.length === 0) return <p className="text-sm text-ink-muted">Nothing matches every word. Try fewer.</p>;
  return (
    <ul className="max-w-3xl divide-y divide-divider">
      {hits.data.map((h) => <Hit key={`${h.source}/${h.path}#${h.anchor ?? ""}`} hit={h} manual={titles.get(h.source) ?? h.source} />)}
    </ul>
  );
}

function Hit({ hit, manual }: { hit: DocsHit; manual: string }) {
  return (
    <li className="py-3">
      <Link to={docsPath(hit.source, hit.path, hit.anchor)} className="group block">
        <p className="text-hint text-ink-muted">{manual} › {hit.title}</p>
        <p className="text-sm font-medium text-ink group-hover:underline">{hit.heading ?? hit.title}</p>
        <p className="line-clamp-2 text-hint text-ink-muted">{hit.snippet}</p>
      </Link>
    </li>
  );
}

function DocsReader({ source, path }: { source: string; path: string }) {
  const index = useDocsIndex();
  const manual = index.data?.find((s) => s.source === source);
  const page = useDocsPage(source, path);

  if (!path) {
    if (index.isError) return <LoadError label="Couldn't load the docs." error={index.error} onRetry={() => index.refetch()} />;
    if (!index.data) return <Loading label="Loading the docs…" />;
    if (!manual?.pages.length) return <NotThere what="That manual isn't here, or isn't one you can read." />;
    return <Navigate to={docsPath(source, manual.pages[0].path)} replace />;
  }

  return (
    <div className="flex flex-col gap-8 lg:flex-row">
      <aside className="shrink-0 lg:w-56">
        <Link to="/docs" className="text-hint text-ink-muted hover:text-ink">Docs</Link>
        {manual && <ManualNav manual={manual} active={path} />}
      </aside>
      <div className="min-w-0 flex-1">
        {page.isError ? (
          <NotThere what="That page isn't in the manual, or isn't one you can read." />
        ) : !page.data ? (
          <Loading label="Loading the page…" />
        ) : (
          <article className="space-y-6">
            <PageHeader
              title={page.data.page.title}
              // fog's own pages have no front matter: their summary is
              // their opening paragraph, which the page goes on to say.
              description={page.data.source.source === FOG_SOURCE ? undefined : page.data.page.summary}
              actions={page.data.source.url ? (
                <ButtonLink href={page.data.source.url}>
                  <ExternalLink className="h-4 w-4" aria-hidden /> Open {page.data.source.title}
                </ButtonLink>
              ) : undefined}
            />
            <Suspense fallback={<Loading label="Loading the page…" />}>
              <DocBody source={page.data.source} path={page.data.page.path} body={page.data.page.body} />
            </Suspense>
            <p className="border-t border-hair pt-3 text-hint text-ink-muted">
              For {AUDIENCE_LABEL[page.data.page.audience].toLowerCase()}.{" "}
              {page.data.source.source === FOG_SOURCE ? "Fog" : page.data.source.title}{" "}
              <span className="font-mono text-xs">{page.data.source.commit.slice(0, 12)}</span>
              {page.data.page.truncated && " · Only the first part of this page is shown."}
            </p>
            <ReportProblem key={`${source}/${page.data.page.path}`} source={source} page={page.data.page.path} />
          </article>
        )}
      </div>
    </div>
  );
}

// Saying a page is wrong files it in the Inbox, as an issue of the app's,
// for whoever keeps the app to correct: the same door an agent uses over
// MCP (fog_docs_report).
function ReportProblem({ source, page }: { source: string; page: string }) {
  const [open, setOpen] = useState(false);
  const [problem, setProblem] = useState("");
  const send = useMutation({ mutationFn: () => post<{ issue: number }>("/api/docs/report", { source, page, problem }) });
  if (send.isSuccess) return <p className="text-hint text-ink-muted">Thanks. It's in the Inbox for whoever keeps this page.</p>;
  if (!open) {
    return (
      <button type="button" onClick={() => setOpen(true)} className="text-hint text-ink-muted underline hover:text-ink">
        Something's wrong with this page
      </button>
    );
  }
  return (
    <form
      className="max-w-lg space-y-2"
      onSubmit={(e) => {
        e.preventDefault();
        send.mutate();
      }}
    >
      <label className="field-label block" htmlFor="docs-problem">What's wrong, or missing?</label>
      <textarea
        id="docs-problem"
        rows={3}
        value={problem}
        onChange={(e) => setProblem(e.target.value)}
        placeholder="What it says, and what you found instead"
        className={`${controlArea} w-full`}
      />
      {send.isError && <p className="text-hint text-warn">{send.error instanceof Error ? send.error.message : "It didn't go through."}</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
        <Button variant="primary" type="submit" disabled={!problem.trim() || send.isPending}>Send</Button>
      </div>
    </form>
  );
}

function ManualNav({ manual, active }: { manual: DocsSource; active: string }) {
  return (
    <nav aria-label={`${manual.title} manual`} className="mt-3 space-y-4">
      <p className="subhead">{manual.title}</p>
      {groupPages(manual.pages).map((g, i) => (
        <div key={g.label || i} className="space-y-0.5">
          {g.label && <p className="group-label px-2 pb-1">{g.label}</p>}
          {g.pages.map((p) => (
            <NavLink
              key={p.path}
              to={docsPath(manual.source, p.path)}
              className={`block rounded-md px-2 py-1 text-sm ${p.path === active ? "bg-accent/10 text-accent" : "text-ink-muted hover:bg-hover hover:text-ink"}`}
            >
              {p.title}
            </NavLink>
          ))}
        </div>
      ))}
    </nav>
  );
}

function NotThere({ what }: { what: string }) {
  return (
    <div className="space-y-3">
      <p className="text-sm text-ink-muted">{what}</p>
      <Link to="/docs" className="text-sm text-accent underline">All docs</Link>
    </div>
  );
}
