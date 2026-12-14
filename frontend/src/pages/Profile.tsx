// Your profile: the name and picture every app that signs you in with fog
// shows — in its sidebar, on fog's "Continue as" page, beside what you
// write. Set here once; apps read it at sign-in (the ID token's name and
// picture), from fog's people directory, and over SCIM
// (docs/signin-contract.md "Profile").

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, patch, putBlob, type Profile } from "../api";
import { ErrorLine, LoadError, Loading } from "../components/Async";
import AvatarEditor from "../components/AvatarEditor";
import Button from "../components/Button";
import Field from "../components/Field";
import PageHeader from "../components/PageHeader";
import PersonAvatar from "../components/PersonAvatar";
import { useConfirm } from "../components/ConfirmDialog";
import { useErrorLine } from "../lib/useErrorLine";
import { meQuery, personMeQuery } from "../queries";

export default function ProfilePage() {
  const qc = useQueryClient();
  const me = useQuery(meQuery);
  const [name, setName] = useState<string | null>(null);
  const [editing, setEditing] = useState(false);
  const err = useErrorLine();
  const [confirm, confirmDialog] = useConfirm();

  // What the page shows is the server's answer: the profile every save
  // returns is written into the queries the shell reads, so the dock and
  // this page change together, and only once fog has it.
  function landed(p: Profile) {
    qc.setQueryData(meQuery.queryKey, (m) => (m ? { ...m, displayName: p.displayName, avatar: p.avatar } : m));
    qc.invalidateQueries({ queryKey: personMeQuery.queryKey });
  }

  const rename = useMutation({
    mutationFn: (displayName: string) => patch<Profile>("/api/people/me", { displayName }),
    onMutate: err.clear,
    onSuccess: (p) => { landed(p); setName(null); },
    onError: err.fail("Couldn't save your name"),
  });
  const remove = useMutation({
    mutationFn: () => del<Profile>("/api/people/me/avatar"),
    onMutate: err.clear,
    onSuccess: landed,
    onError: err.fail("Couldn't remove your picture"),
  });

  const data = me.data;
  const shown = data ? data.displayName || data.handle : "";

  if (me.isLoading) return <Loading label="Reading your profile…" />;
  if (!data) return <LoadError label="Couldn't read your profile." error={me.error} onRetry={() => me.refetch()} />;

  const draft = name ?? shown;
  const dirty = name !== null && name.trim() !== shown;

  return (
    <div className="mx-auto max-w-2xl space-y-8">
      <PageHeader title="Your profile" description="How you appear in every app that signs you in with fog." />

      <section className="flex flex-col gap-5 rounded-lg border border-veil-edge bg-veil p-5 sm:flex-row sm:items-center">
        <PersonAvatar name={shown} avatar={data.avatar} className="size-20" text="text-2xl" />
        <div className="min-w-0 flex-1 space-y-2">
          <p className="text-sm text-ink-muted">
            {data.avatar ? "Your picture shows in each app's sidebar, and when an app asks you to sign in." : "No picture yet: apps show your initials."}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button onClick={() => setEditing(true)}>{data.avatar ? "Change picture" : "Add a picture"}</Button>
            {data.avatar && (
              <Button variant="ghost" disabled={remove.isPending}
                onClick={async () => {
                  if (await confirm({ title: "Remove your picture?", body: "Apps go back to showing your initials.", action: "Remove", danger: true })) remove.mutate();
                }}>
                {remove.isPending ? "Removing…" : "Remove"}
              </Button>
            )}
          </div>
        </div>
      </section>

      <form className="space-y-3"
        onSubmit={(e) => { e.preventDefault(); if (dirty) rename.mutate(draft); }}>
        <Field label="Name" value={draft} maxLength={64} autoComplete="name"
          hint="What apps call you. Left blank, it's your handle."
          onChange={(e) => setName(e.target.value)} />
        <p className="text-hint text-ink-muted">
          You sign in as <span className="font-mono text-ink">@{data.handle}</span>; your name can be anything.
        </p>
        <div className="flex items-center gap-3">
          <Button type="submit" variant="primary" disabled={!dirty || rename.isPending}>{rename.isPending ? "Saving…" : "Save name"}</Button>
          {dirty && <Button type="button" variant="ghost" onClick={() => setName(null)}>Undo</Button>}
        </div>
      </form>

      <ErrorLine error={err.error} />
      {confirmDialog}

      {editing && (
        <AvatarEditor name={shown} onClose={() => setEditing(false)}
          onSave={async (png) => landed(await putBlob<Profile>("/api/people/me/avatar", png))} />
      )}
    </div>
  );
}
