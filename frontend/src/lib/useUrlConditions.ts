// A table's filter conditions (fog-ui's filter strip), kept in the URL so a
// filtered view survives a reload and can be linked:
//
//   ?c.status=equals:open&c.who=equals:alice&match=any
//
// The conditions live in state (the strip's pills keep their ids while one
// is edited) and are written to the URL as they change; a URL that changes
// under the page — back, a link — is read again.
//
// A table with a default view (errors open to "open") leaves the URL clean
// while it shows that default, and says ?c=none when every filter has been
// taken off, so the default doesn't come back on reload.

import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { newCondition, type Condition, type ConditionOperator } from "@/fog-ui/fog/table-engine";
import { readConditions, writeConditions } from "@/fog-ui/fog/table-params";

interface DefaultCondition {
  field: string;
  operator: ConditionOperator;
  value: string;
}

interface Options {
  /** The fields read from the URL; any other c.* name is left alone. */
  fields: readonly string[];
  /** The view with nothing in the URL. Default: no filters. */
  defaults?: readonly DefaultCondition[];
}

interface State {
  key: string;
  conditions: Condition[];
  matchAll: boolean;
}

/** The URL's condition names, as one string, to notice when they change. */
function urlKey(params: URLSearchParams): string {
  return [...params]
    .filter(([name]) => name === "c" || name === "match" || name.startsWith("c."))
    .map(([name, value]) => `${name}=${value}`)
    .join("&");
}

function isDefault(conditions: readonly Condition[], defaults: readonly DefaultCondition[]): boolean {
  return (
    conditions.length === defaults.length &&
    conditions.every((c, i) => c.field === defaults[i]!.field && c.operator === defaults[i]!.operator && c.value === defaults[i]!.value)
  );
}

function write(params: URLSearchParams, conditions: Condition[], matchAll: boolean, defaults: readonly DefaultCondition[]): URLSearchParams {
  const next = writeConditions(params, { conditions: isDefault(conditions, defaults) ? [] : conditions, matchAll });
  next.delete("c");
  if (conditions.length === 0 && defaults.length > 0) next.set("c", "none");
  return next;
}

function read(params: URLSearchParams, fields: readonly string[], defaults: readonly DefaultCondition[]): State {
  const key = urlKey(params);
  if (params.get("c") === "none") return { key, conditions: [], matchAll: params.get("match") !== "any" };
  const found = readConditions(params, { fields });
  if (found.conditions.length > 0) return { key, ...found };
  const conditions = defaults.map((d) => newCondition({ key: d.field, label: d.field, kind: "text" }, d.operator, d.value));
  return { key, conditions, matchAll: true };
}

export function useUrlConditions({ fields, defaults = [] }: Options) {
  const [params, setParams] = useSearchParams();
  const key = urlKey(params);
  const [state, setState] = useState<State>(() => read(params, fields, defaults));
  let current = state;
  if (state.key !== key) {
    // The URL changed under the page (back, a link): read it again.
    current = read(params, fields, defaults);
    setState(current);
  }

  const set = (conditions: Condition[], matchAll: boolean) => {
    const next = write(params, conditions, matchAll, defaults);
    setState({ key: urlKey(next), conditions, matchAll });
    setParams(next, { replace: true });
  };

  return {
    conditions: current.conditions,
    matchAll: current.matchAll,
    onConditionsChange: (conditions: Condition[]) => set(conditions, current.matchAll),
    onMatchAllChange: (matchAll: boolean) => set(current.conditions, matchAll),
  };
}
