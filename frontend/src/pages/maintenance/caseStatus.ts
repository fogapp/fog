import type { CaseView } from "../../api";

const STATUS_WORD: Record<string, string> = {
  working: "working",
  waiting: "waiting for you",
  proposed: "patch proposed",
  planned: "plan ready",
  applying: "applying",
  watching: "watching",
  closed: "closed",
  failed: "failed",
};

// What a case is doing, in a word or two.
export function caseStatusWord(c: CaseView) {
  return c.running ? "working" : (STATUS_WORD[c.status] ?? c.status);
}
