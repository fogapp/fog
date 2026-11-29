// useErrorLine owns the one line of error text a section shows under its
// controls. A mutation wires it as `onMutate: err.clear` and
// `onError: err.fail("Couldn't save")`: clearing when an attempt starts,
// rather than when it succeeds, is what keeps a stale failure from outliving
// a later success — the half each hand-written site used to forget. Render
// it with <ErrorLine>.

import { useCallback, useMemo, useState } from "react";
import { errorText } from "../components/Async";

export function useErrorLine() {
  const [error, set] = useState("");
  const clear = useCallback(() => set(""), []);
  // fail returns the handler, so the fallback label sits where it is wired.
  const fail = useCallback((label: string) => (e: unknown) => set(errorText(e, label)), []);
  return useMemo(() => ({ error, clear, fail, set }), [error, clear, fail]);
}
