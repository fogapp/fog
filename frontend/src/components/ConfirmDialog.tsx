// Asking before a step that can't be taken back. The browser's confirm()
// is a grey box from another product, with "OK" for a button whether the
// step reboots the server or forgets a key; this is fog's own dialog, with
// the question as its title, the consequences under it, and a button that
// names the step. A destructive step's button is amber, never red —
// nothing in a house is an emergency.
//
//   const [ask, dialog] = useConfirm();
//   if (await ask({ title: "Reboot the server?", body: "…", action: "Reboot" })) …
//   return <>…{dialog}</>;

import { useRef, useState, type ReactNode } from "react";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "@/fog-ui/ui/alert-dialog";
import Button from "./Button";

export interface ConfirmRequest {
  // The question, as a title: "Remove share media?"
  title: string;
  // What happens, in a sentence or two.
  body?: ReactNode;
  // The step, as its button: "Remove", "Reboot", "Recover everything".
  action: string;
  // Amber button: the step deletes, stops or replaces something.
  danger?: boolean;
}

export function useConfirm(): [(req: ConfirmRequest) => Promise<boolean>, ReactNode] {
  const [req, setReq] = useState<ConfirmRequest | null>(null);
  const resolve = useRef<(ok: boolean) => void>(() => {});
  // What had focus when we asked (the button for the step), for focus to
  // go back to once answered; Radix only returns it to its own trigger.
  const opener = useRef<HTMLElement | null>(null);
  const ask = (r: ConfirmRequest) =>
    new Promise<boolean>((res) => {
      resolve.current = res;
      opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setReq(r);
    });
  const answer = (ok: boolean) => {
    setReq(null);
    resolve.current(ok);
  };
  // fog-ui's alert dialog: it must be answered, so a click on the dimmed
  // page doesn't count as one; Escape is Cancel. Drawn like Modal.
  const dialog = req && (
    <AlertDialog open onOpenChange={(open) => !open && answer(false)}>
      <AlertDialogContent
        // With no body there is nothing to describe it; saying so keeps Radix quiet.
        {...(req.body ? {} : { "aria-describedby": undefined })}
        onEscapeKeyDown={(e) => {
          // Handled here, so a page-level Escape doesn't also fire.
          e.preventDefault();
          answer(false);
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          opener.current?.focus();
        }}
        className="flex max-h-[80vh] flex-col gap-0 rounded-xl border-veil-edge bg-fog-900 p-0 text-ink shadow-2xl shadow-black/50"
      >
        <div className="border-b border-hair px-4 py-3">
          <AlertDialogTitle className="text-sm leading-normal font-medium text-ink">{req.title}</AlertDialogTitle>
        </div>
        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-4 py-4">
          {req.body && (
            <AlertDialogDescription asChild>
              <div className="space-y-2 text-sm text-ink-muted">{req.body}</div>
            </AlertDialogDescription>
          )}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => answer(false)}>Cancel</Button>
            {/* The step is the default: Enter takes it, as it did in the browser's box. */}
            <Button variant={req.danger ? "danger" : "primary"} onClick={() => answer(true)} autoFocus>
              {req.action}
            </Button>
          </div>
        </div>
      </AlertDialogContent>
    </AlertDialog>
  );
  return [ask, dialog];
}
