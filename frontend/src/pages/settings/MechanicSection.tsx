// The mechanic's provider: the model Maintenance runs on, its ways to that
// model (think, and a key of its own to fall back on), and where it reads
// Glass. Keys go in and never come back out — the page learns only that one
// is set, so a blank field means "leave it".

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, post, put, type MaintenanceProvider, type MaintenanceSettings } from "../../api";
import { ErrorLine, LoadError, Loading, errorText } from "../../components/Async";
import Button from "../../components/Button";
import Field from "../../components/Field";
import Segmented from "../../components/Segmented";
import SettingRow, { SettingRows } from "../../components/SettingRow";
import Toggle from "../../components/Toggle";
import { Section } from "../../components/Section";
import { maintenanceProviderQuery, maintenanceSettingsQuery } from "../../queries";
import { useErrorLine } from "../../lib/useErrorLine";

export default function MechanicSection() {
  const qc = useQueryClient();
  const q = useQuery(maintenanceProviderQuery);
  const [model, setModel] = useState<string | null>(null);
  const [apiKey, setApiKey] = useState("");
  const [keyProvider, setKeyProvider] = useState<MaintenanceProvider["keyProvider"] | null>(null);
  const [glassUrl, setGlassUrl] = useState<string | null>(null);
  const [glassToken, setGlassToken] = useState("");
  const err = useErrorLine();
  const save = useMutation({
    mutationFn: (body: Record<string, string>) => put<MaintenanceProvider>("/api/maintenance/provider", body),
    onMutate: err.clear,
    onSuccess: (p) => {
      setApiKey("");
      setGlassToken("");
      setModel(null);
      setKeyProvider(null);
      setGlassUrl(null);
      qc.setQueryData(maintenanceProviderQuery.queryKey, p);
    },
    onError: err.fail("Couldn't save the mechanic's settings"),
  });
  const p = q.data;
  const openRouter = (keyProvider ?? p?.keyProvider) === "openrouter";
  const body = (): Record<string, string> => {
    const b: Record<string, string> = {};
    if (model !== null) b.model = model;
    if (apiKey) b.apiKey = apiKey;
    if (keyProvider !== null && keyProvider !== p?.keyProvider) b.keyProvider = keyProvider;
    if (glassUrl !== null) b.glassUrl = glassUrl;
    if (glassToken) b.glassToken = glassToken;
    return b;
  };
  return (
    <Section
      id="mechanic"
      title="Maintenance mechanic"
      description="The agent on the Maintenance page. It reads what the Inbox raises (and Glass, when connected), works in a sandbox, and changes nothing until you approve its plan."
    >
      {!p && !q.isError && <Loading label="Loading…" />}
      {q.isError && <LoadError label="Couldn't load the mechanic's settings." error={q.error} onRetry={() => q.refetch()} />}
      {p && <ThinkRoute p={p} />}
      {p && (
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            save.mutate(body());
          }}
        >
          <div className="grid max-w-xl gap-3 sm:grid-cols-2">
            <Field label="Model" value={model ?? p.model} onChange={(e) => setModel(e.target.value)} placeholder="claude-opus-5-5" />
            <div className="space-y-2">
              <Field
                label={`${openRouter ? "OpenRouter" : "Anthropic"} API key${p.keySet ? " (set — type to replace)" : ""}`}
                type="password"
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                placeholder={p.keySet ? "••••••••" : openRouter ? "sk-or-…" : "sk-ant-…"}
                autoComplete="off"
              />
              <Segmented
                label="Whose key this is"
                options={[{ id: "anthropic", label: "Anthropic" }, { id: "openrouter", label: "OpenRouter" }] as const}
                value={keyProvider ?? p.keyProvider}
                onChange={setKeyProvider}
              />
            </div>
            <Field label="Glass MCP address" value={glassUrl ?? p.glassUrl ?? ""} onChange={(e) => setGlassUrl(e.target.value)} placeholder="https://glass.example/mcp" />
            <Field
              label={p.glassTokenSet ? "Glass token (set — type to replace)" : "Glass token"}
              type="password"
              value={glassToken}
              onChange={(e) => setGlassToken(e.target.value)}
              autoComplete="off"
            />
          </div>
          <div className="flex items-center gap-2">
            <Button type="submit" variant="primary" disabled={save.isPending || Object.keys(body()).length === 0}>
              {save.isPending ? "Saving…" : "Save"}
            </Button>
            {p.keySet && (
              <Button type="button" variant="danger" disabled={save.isPending} onClick={() => save.mutate({ apiKey: "" })}>
                Remove key
              </Button>
            )}
          </div>
          <p className="text-xs text-ink-muted">
            {p.think === "connected"
              ? p.keySet
                ? "The mechanic asks think. Its own key answers only when think can't be reached or won't serve it — not when the model's provider refuses a request, or when think's spending cap is reached."
                : "The mechanic asks think, and has nothing to fall back on: add a key of its own if it should still work when think is what's broken."
              : p.keySet
                ? "The mechanic is ready, on its own key."
                : "With neither think nor a key the mechanic is off; the Maintenance page still shows drift and patches."}
          </p>
          <p className="text-xs text-ink-muted">
            Name the model as Anthropic does (claude-opus-5-5): think takes that name, and OpenRouter is asked for it under its own
            (anthropic/claude-opus-5.5). A name with a maker in it, like openai/gpt-5, goes to think or OpenRouter as written.
            {openRouter && " Asked directly, OpenRouter isn't sent Anthropic's fallback for a declined request, so a decline ends the turn."}
          </p>
          <ErrorLine error={err.error} />
        </form>
      )}
      {p?.ready && <AutoInvestigate />}
      <HandOff />
    </Section>
  );
}

// The mechanic's first way to a model, when a think is installed: think
// holds the provider keys and keeps the account of what was asked.
function ThinkRoute({ p }: { p: MaintenanceProvider }) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (connect: boolean) =>
      connect ? post<MaintenanceProvider>("/api/maintenance/provider/think") : del<MaintenanceProvider>("/api/maintenance/provider/think"),
    onSuccess: (next) => qc.setQueryData(maintenanceProviderQuery.queryKey, next),
  });
  if (p.think === "") return null;
  const connected = p.think === "connected";
  return (
    <SettingRows>
      <SettingRow
        label="Ask think for the model"
        hint={
          connected
            ? "Think made the mechanic a key, listed there as fog. The mechanic can only reach a frontier model once that key is allowed them on think's Frontier models page: until then think keeps it to the household's own models, and the mechanic uses its own key if it has one."
            : "Think is installed. Connected, the mechanic asks it first, with the provider keys think holds, and its requests are in think's history with what they cost. You then allow fog frontier models on think's Frontier models page."
        }
        error={change.isError ? errorText(change.error, "Couldn't change the mechanic's connection to think") : undefined}
      >
        <Button type="button" variant={connected ? "danger" : "primary"} disabled={change.isPending} onClick={() => change.mutate(!connected)}>
          {change.isPending ? "Working…" : connected ? "Disconnect" : "Connect"}
        </Button>
      </SettingRow>
    </SettingRows>
  );
}

// Shown only with a Devop installed: it needs neither the mechanic's key
// nor Maintenance turned on.
function HandOff() {
  const qc = useQueryClient();
  const q = useQuery(maintenanceSettingsQuery);
  const save = useMutation({
    mutationFn: (s: Partial<MaintenanceSettings>) => put<MaintenanceSettings>("/api/maintenance/settings", s),
    onSuccess: (s) => qc.setQueryData(maintenanceSettingsQuery.queryKey, s),
  });
  if (!q.data?.devop) return null;
  return (
    <SettingRows>
      <SettingRow
        label="Hand new errors to Devop"
        hint="Send each new or regressed error of an app built from a repository to Devop, which investigates it and fixes it there by pull request. Fog watches the deploy that follows and tells Devop when the error is gone. Errors Devop can't take stay with the mechanic."
      >
        <Toggle checked={q.data.handOff} onChange={(v) => save.mutate({ handOff: v })} aria-label="Hand new errors to Devop" />
      </SettingRow>
    </SettingRows>
  );
}

function AutoInvestigate() {
  const qc = useQueryClient();
  const q = useQuery(maintenanceSettingsQuery);
  const save = useMutation({
    mutationFn: (s: Partial<MaintenanceSettings>) => put<MaintenanceSettings>("/api/maintenance/settings", s),
    onSuccess: (s) => qc.setQueryData(maintenanceSettingsQuery.queryKey, s),
  });
  if (!q.data) return null;
  return (
    <SettingRows>
      <SettingRow
        label="Investigate new errors on its own"
        hint="Open a case for each new or regressed error as it arrives (at most six an hour). The mechanic stops at a proposed patch: applying one always waits for you."
      >
        <Toggle checked={q.data.autoInvestigate} onChange={(v) => save.mutate({ autoInvestigate: v })} aria-label="Investigate new errors on its own" />
      </SettingRow>
    </SettingRows>
  );
}
