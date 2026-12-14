import { Children, isValidElement, useEffect, type ReactNode } from "react";
import ReactMarkdown, { defaultUrlTransform } from "react-markdown";
import remarkGfm from "remark-gfm";
import { Link, useLocation } from "react-router-dom";
import { anchorOf, resolveDocLink, type DocsSource } from "../../lib/docs";

// A manual's page, read at length. The notes elsewhere in fog render
// headings as bold lines (MarkdownImpl), for a few paragraphs in a card; a
// page here is the whole of what is on screen, so its headings are
// headings, each with the anchor a search result or an issue links to.
// react-markdown never injects raw HTML: a page's markup is text.

function textOf(children: ReactNode): string {
  return Children.toArray(children)
    .map((c) => (typeof c === "string" || typeof c === "number" ? String(c) : isValidElement<{ children?: ReactNode }>(c) ? textOf(c.props.children) : ""))
    .join("");
}

function heading(Tag: "h2" | "h3", cls: string) {
  return function Heading({ children }: { children?: ReactNode }) {
    const id = anchorOf(textOf(children));
    return (
      <Tag id={id} className={`group scroll-mt-20 ${cls}`}>
        {children}
        <a href={`#${id}`} aria-label="Link to this section" className="ml-2 text-ink-faint opacity-0 hover:text-ink-muted group-hover:opacity-100">#</a>
      </Tag>
    );
  };
}

const H2 = heading("h2", "pt-6 text-heading font-semibold");
const H3 = heading("h3", "pt-3 subhead");

export default function DocBody({ source, path, body }: { source: DocsSource; path: string; body: string }) {
  const { hash } = useLocation();

  // Land on the section the link named, once the page has rendered.
  useEffect(() => {
    if (!hash) {
      window.scrollTo({ top: 0 });
      return;
    }
    document.getElementById(decodeURIComponent(hash.slice(1)))?.scrollIntoView({ block: "start" });
  }, [hash, path, body]);

  return (
    <div className="min-w-0 max-w-2xl space-y-3 break-words text-sm leading-relaxed text-ink">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        urlTransform={(url) => (url === "key:" || url === "value:" ? url : defaultUrlTransform(url))}
        components={{
          a: ({ children, href = "" }) => {
            // A key to press, or a value the app shows: a chip, not a link (docs-contract.md, "Keys and values").
            if (href === "key:") {
              return (
                <kbd className="inline-block min-w-[1.5em] rounded-[0.3em] border border-b-2 border-edge bg-background px-[0.35em] text-center font-sans text-[0.875em] font-medium leading-[1.35] text-ink">
                  {children}
                </kbd>
              );
            }
            if (href === "value:") {
              return <span className="whitespace-nowrap rounded-[0.35em] bg-code px-[0.4em] py-[0.05em] text-[0.9375em] font-medium text-ink">{children}</span>;
            }
            const link = resolveDocLink(source, path, href);
            if (link.kind === "page") {
              return <Link to={link.to} className="text-accent underline">{children}</Link>;
            }
            return <a href={link.href} target="_blank" rel="noreferrer" className="text-accent underline">{children}</a>;
          },
          h1: H2,
          h2: H2,
          h3: H3,
          h4: ({ children }) => <p className="font-semibold">{children}</p>,
          strong: ({ children }) => <strong className="font-semibold">{children}</strong>,
          ul: ({ children }) => <ul className="list-disc space-y-1 pl-5">{children}</ul>,
          ol: ({ children }) => <ol className="list-decimal space-y-1 pl-5">{children}</ol>,
          code: ({ children }) => (
            <code className="rounded border border-hair bg-code px-1 py-0.5 font-mono text-xs text-ink">{children}</code>
          ),
          pre: ({ children }) => (
            <pre className="overflow-x-auto rounded-lg border border-hair bg-code p-3 text-xs [&_code]:border-0 [&_code]:bg-transparent [&_code]:p-0">
              {children}
            </pre>
          ),
          blockquote: ({ children }) => <blockquote className="border-l-2 border-edge pl-3 text-ink-muted">{children}</blockquote>,
          hr: () => <hr className="border-hair" />,
          table: ({ children }) => (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-cell">{children}</table>
            </div>
          ),
          thead: ({ children }) => <thead className="caps-label border-b border-hair-strong">{children}</thead>,
          th: ({ children }) => <th className="py-2 pr-3 font-medium">{children}</th>,
          td: ({ children }) => <td className="border-b border-divider py-2 pr-3 align-top">{children}</td>,
          img: ({ alt }) => <span className="text-ink-muted">[{alt || "picture"}]</span>,
        }}
      >
        {body}
      </ReactMarkdown>
    </div>
  );
}
