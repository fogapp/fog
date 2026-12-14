// Admin tokens: the credential the fog command, a CI job or any other
// client of /admin/v1 holds to run this server without this UI
// (docs/admin-contract.md). One per client, like the MCP tokens on the AI
// page, and for the same reasons: each can be revoked alone, and the audit
// log names the one that acted. A token opens /admin/v1 and nothing else.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, post, type AdminToken } from "../../api";
import { ErrorLine, LoadError, Loading } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import CopyButton from "../../components/CopyButton";
import Field from "../../components/Field";
import { Section, StatusLine } from "../../components/Section";
import Segmented from "../../components/Segmented";
import { RowItem, RowList } from "../../components/SettingRow";
import SettingsLink from "../../components/SettingsLink";
import { SettingsPage } from "./Frame";
import { adminTokensQuery } from "../../queries";
import { useErrorLine } from "../../lib/useErrorLine";
import { formatDate, formatDateTime } from "../../lib/format";

type Scope = AdminToken["scope"];

const SCOPES: readonly { id: Scope; label: string; hint: string }[] = [
  { id: "write", label: "Read and write", hint: "May apply manifests, change settings, deploy and delete apps" },
  { id: "read", label: "Read only", hint: "May read apps and settings, and ask what an apply would change" },
];

export default function Tokens() {
  const qc = useQueryClient();
  const list = useQuery(adminTokensQuery);
  const [creating, setCreating] = useState(false);
  const err = useErrorLine();
  // The newly minted plaintext, kept with the token it belongs to.
  const [fresh, setFresh] = useState<{ id: number; name: string; token: string } | null>(null);
  const [ask, dialog] = useConfirm();

  const revoke = useMutation({
    mutationFn: (id: number) => del(`/api/settings/admin-tokens/${id}`),
    onMutate: err.clear,
    onSuccess: (_data, id) => {
      if (fresh?.id === id) setFresh(null);
      return qc.invalidateQueries({ queryKey: adminTokensQuery.queryKey });
    },
    onError: err.fail("Couldn't revoke the token"),
  });

  const tokens = list.data?.tokens;
  const origin = window.location.origin;

  return (
    <SettingsPage
      description={
        <>
          Everything about an app that this UI sets can be kept as files in a repository and applied from a terminal
          or a CI job, with the <span className="font-mono text-ink">fog</span> command. It signs in with a token
          from this page.
        </>
      }
      status={
        !tokens ? undefined : tokens.length === 0 ? (
          <StatusLine>Off — nothing outside this UI can manage the server until a token exists.</StatusLine>
        ) : (
          <StatusLine tone="ok">On — {tokens.length} token{tokens.length === 1 ? "" : "s"}.</StatusLine>
        )
      }
      actions={!creating && <Button variant="primary" onClick={() => { setCreating(true); setFresh(null); }}>New token</Button>}
    >
      <Section
        id="tokens"
        title="Tokens"
        description="One per client — name it after what will hold it, so the activity log and this list stay readable."
      >
        {creating && (
          <TokenForm
            onCreated={(t) => {
              setFresh(t);
              setCreating(false);
            }}
            onCancel={() => setCreating(false)}
          />
        )}
        {fresh && (
          <div className="space-y-2 rounded-lg border border-accent/30 bg-accent/10 p-4 text-sm">
            <p className="text-accent">
              The token for <span className="font-mono">{fresh.name}</span> is shown once — copy it now. Only a digest is
              stored; if it's lost, revoke it and create another.
            </p>
            <CopyRow text={fresh.token} />
            <Button variant="ghost" size="sm" onClick={() => setFresh(null)}>Dismiss</Button>
          </div>
        )}
        {!tokens && !list.isError && <Loading label="Loading tokens…" />}
        {list.isError && <LoadError label="Couldn't load the token list." error={list.error} onRetry={() => list.refetch()} />}
        {tokens && tokens.length === 0 && !creating && <p className="text-sm text-ink-muted">No tokens.</p>}
        {tokens && tokens.length > 0 && (
          <RowList>
            {tokens.map((t) => (
              <RowItem
                key={t.id}
                title={
                  <span className="flex items-center gap-2">
                    <span className="truncate">{t.name}</span>
                    {t.scope === "read" && (
                      <span className="rounded-full border border-edge px-1.5 text-[11px] font-normal text-ink-muted">read only</span>
                    )}
                  </span>
                }
                meta={
                  <>
                    Created {formatDate(t.createdAt)} ·{" "}
                    {t.lastUsedAt ? `last used ${formatDateTime(t.lastUsedAt)}` : "never used"}
                  </>
                }
                actions={
                  <Button
                    size="sm"
                    variant="danger"
                    disabled={revoke.isPending && revoke.variables === t.id}
                    onClick={async () => {
                      if (await ask({ title: `Revoke the token for ${t.name}?`, body: "Whatever holds it is cut off immediately.", action: "Revoke", danger: true })) {
                        revoke.mutate(t.id);
                      }
                    }}
                  >
                    {revoke.isPending && revoke.variables === t.id ? "Revoking…" : "Revoke"}
                  </Button>
                }
              />
            ))}
          </RowList>
        )}
        <ErrorLine error={err.error} />
      </Section>

      <Section id="use" title="Use it">
        <p className="text-xs text-ink-muted">
          Tell the <span className="font-mono text-ink">fog</span> command where this server is and give it a token,
          then write the server's apps and settings out as files:
        </p>
        <CopyRow text={`export FOG_URL=${origin} FOG_TOKEN=<token>\nfog export -o my-server`} />
        <p className="text-xs text-ink-muted">
          Keep that directory in a repository. <span className="font-mono text-ink">fog diff -f my-server</span> says
          what applying it would change, and <span className="font-mono text-ink">fog apply -f my-server</span> makes
          the server match it. Applying the same files twice changes nothing.
        </p>
        <p className="text-xs text-ink-muted">
          On the server itself, <span className="font-mono text-ink">fogd token create --name ci</span> mints a token
          without this page.
        </p>
      </Section>

      <Section id="security" title="Security">
        <ul className="list-disc space-y-1.5 pl-5 text-xs text-ink-muted">
          <li>
            A read-and-write token is as powerful as an operator is over the apps: it can install, change, deploy and
            delete them, and change the server's settings. Treat it like a password.
          </li>
          <li>
            A token opens <span className="font-mono text-ink-muted">/admin/v1</span> and nothing else. It can't manage
            people, read Drive, open a terminal, or mint another token.
          </li>
          <li>
            Every change made with one lands in the activity log (<SettingsLink to="server/activity" />) as{" "}
            <span className="font-mono text-ink-muted">api:&lt;token name&gt;</span>.
          </li>
          <li>Only a digest is stored. Revoking a token cuts off whatever holds it immediately.</li>
        </ul>
      </Section>
      {dialog}
    </SettingsPage>
  );
}

function TokenForm({ onCreated, onCancel }: {
  onCreated: (t: { id: number; name: string; token: string }) => void;
  onCancel: () => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [scope, setScope] = useState<Scope>("write");
  const err = useErrorLine();
  const create = useMutation({
    mutationFn: (clientName: string) =>
      post<AdminToken & { token: string }>("/api/settings/admin-tokens", { name: clientName, scope }),
    onMutate: err.clear,
    onSuccess: (created) => {
      onCreated({ id: created.id, name: created.name, token: created.token });
      return qc.invalidateQueries({ queryKey: adminTokensQuery.queryKey });
    },
    onError: err.fail("Couldn't create the token"),
  });
  return (
    <form
      className="space-y-4 rounded-lg border border-veil-edge bg-veil p-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (name.trim()) create.mutate(name.trim());
      }}
    >
      <div className="max-w-sm">
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={40} placeholder="ci" autoFocus />
      </div>
      <div className="space-y-1.5">
        <Segmented label="What the token may do" options={SCOPES} value={scope} onChange={setScope} />
        <p className="text-xs text-ink-muted">{SCOPES.find((s) => s.id === scope)?.hint}.</p>
      </div>
      <div className="flex items-center gap-2">
        <Button type="submit" variant="primary" disabled={create.isPending || !name.trim()}>
          {create.isPending ? "Creating…" : "Create token"}
        </Button>
        <Button type="button" onClick={onCancel}>Cancel</Button>
      </div>
      <ErrorLine error={err.error} />
    </form>
  );
}

function CopyRow({ text }: { text: string }) {
  return (
    <div className="flex items-center gap-2">
      <code className="min-w-0 flex-1 whitespace-pre-wrap break-all rounded-md bg-fog-950 p-2 font-mono text-xs text-ink">{text}</code>
      <CopyButton text={text} />
    </div>
  );
}
