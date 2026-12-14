// The passkey: what signs its owner in to fog, and to the apps that ask
// for one. A browser makes one only at the address it is for, so setup,
// which began at whatever address the machine had, moves to fog's own
// first (docs/setup.md, "The passkey").

import { useEffect } from "react";
import { post, type SetupMove } from "../../api";
import { ErrorLine, Spinner } from "../../components/Async";
import { passkeyTrouble } from "../../lib/passkeyOffer";
import { confirmFirst, resumed } from "../../lib/reauth";
import { useAction } from "../../lib/useAction";
import { deviceLabel, passkeysSupported, registerPasskey } from "../../lib/webauthn";
import { useTheme, type Look, type ThemePref } from "../../theme";
import { isThemeId } from "../../themes.generated";
import { Screen } from "./first";
import { Actions, Head } from "./parts";

// Whether this page is at fog's own address, where a passkey can be made.
export const atFog = (domain: string) =>
  domain !== "" && window.location.protocol === "https:" && window.location.hostname === `fog.${domain}`;

export function Passkey({ domain, working, failed, onMade, onNext }: {
  domain: string;
  /** https://fog.<domain> answers. */
  working: boolean;
  /** The domain couldn't be set up. */
  failed: boolean;
  onMade: () => void;
  onNext: () => void;
}) {
  const { pref, palettes } = useTheme();
  const { run, busy, error } = useAction();
  const here = atFog(domain);

  const make = () =>
    run(async () => {
      try {
        await registerPasskey(deviceLabel());
      } catch (e) {
        // Setup left for hours: fog wants the password again, and comes back.
        if (confirmFirst(e, "Your passkey", { act: "passkey" })) return;
        throw passkeyTrouble(e);
      }
      onMade();
    }, "Couldn't make the passkey");
  useEffect(() => {
    if (here && resumed("passkey")) void make();
    // Once, on coming back from confirming.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const move = () =>
    run(async () => {
      const { url } = await post<SetupMove>("/api/setup/guide/move");
      // How it looks is kept by each address's own storage, so it goes along.
      window.location.href = `${url}#${new URLSearchParams({ look: JSON.stringify({ pref, palettes }) })}`;
    }, `Couldn't carry on at fog.${domain}`);

  return (
    <Screen onSubmit={here ? make : move}>
      <Head title="Create your passkey">
        Sign in to Fog and your apps with your fingerprint, face or device PIN. Your password still works until you make one.
      </Head>
      {here ? (
        <>
          {!passkeysSupported() && <p className="text-[15px] text-ink-muted">This browser can't make passkeys. Skip this, then open Fog in another browser to add one.</p>}
          <ErrorLine error={error} />
          <Actions label="Create passkey" busy={busy && "Waiting for your device…"} disabled={!passkeysSupported()} onSkip={onNext} />
        </>
      ) : (
        <>
          <p className="flex min-h-6 items-center gap-2.5 text-[15px] text-ink-muted" aria-live="polite">
            {working ? <>Passkeys only work at Fog's own address, so setup carries on at fog.{domain}.</>
              : failed ? <>Passkeys need your domain, and it isn't set up yet. You can add one later.</>
              : <><Spinner />Getting fog.{domain} ready. This can take a few minutes.</>}
          </p>
          <ErrorLine error={error} />
          <Actions label="Continue" busy={busy && "Opening…"} disabled={!working} onSkip={onNext} />
          {working && <p className="text-hint text-ink-muted">If that page won't open, come back and skip this. Your router may be blocking the address.</p>}
        </>
      )}
    </Screen>
  );
}

// Wears the look chosen before the move, handed over in the address.
export function useCarriedLook() {
  const { setTheme, setPalette } = useTheme();
  useEffect(() => {
    const raw = new URLSearchParams(window.location.hash.slice(1)).get("look");
    if (!raw) return;
    window.history.replaceState(null, "", window.location.pathname + window.location.search);
    try {
      const { pref, palettes } = JSON.parse(raw) as { pref?: unknown; palettes?: Record<string, unknown> };
      for (const look of ["light", "dark", "contrast"] as Look[]) {
        const id = palettes?.[look];
        if (isThemeId(id)) setPalette(look, id);
      }
      if (["system", "light", "dark", "contrast"].includes(pref as string)) setTheme(pref as ThemePref);
    } catch {
      // Not ours: the look is whatever this address had.
    }
  }, [setTheme, setPalette]);
}
