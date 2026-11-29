import { Suspense, lazy } from "react";

// The markdown parser and its GitHub dialect are a chunk of their own
// (MarkdownImpl): most pages that show a note are not first paint, and
// the login screen should not carry a parser. Until it arrives the note
// reads as the plain text it is.
const MarkdownImpl = lazy(() => import("./MarkdownImpl"));

export default function Markdown({ children, breaks, className = "text-ink" }: {
  children: string;
  breaks?: boolean;
  className?: string;
}) {
  return (
    <Suspense fallback={<div className={`whitespace-pre-wrap break-words text-sm leading-relaxed ${className}`}>{children}</div>}>
      <MarkdownImpl breaks={breaks} className={className}>{children}</MarkdownImpl>
    </Suspense>
  );
}

