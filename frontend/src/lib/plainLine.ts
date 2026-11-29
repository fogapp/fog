// plainLine is a markdown note's first line as plain text, for a row's
// one-line subtitle: the fences, backticks and emphasis markers a detail
// page renders would read as noise there.
export function plainLine(md: string): string {
  const line = md.split("\n").find((l) => l.trim() !== "" && !l.trim().startsWith("```")) ?? "";
  return line
    .replace(/^\s{0,3}(#{1,6}\s+|>\s?|[-*+]\s+|\d+[.)]\s+)/, "")
    .replace(/`([^`]*)`/g, "$1")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/(\*\*|__)(.+?)\1/g, "$2")
    .replace(/(^|[^\w*])\*([^*\s][^*]*?)\*(?!\w)/g, "$1$2")
    .trim();
}
