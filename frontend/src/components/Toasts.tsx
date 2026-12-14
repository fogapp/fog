// The app's one toast stack (fog-ui's sonner Toaster), in fog's current
// light or dark: fog switches theme itself, so the toaster is told rather
// than left to follow the system.

import { Toaster } from "@/fog-ui/fog/toaster";
import { useEffect } from "react";
import { confirmedOnly } from "../lib/reauth";
import { notify } from "../lib/toast";
import { useTheme } from "../theme";

export default function Toasts() {
  const { theme } = useTheme();
  // Back from confirming it's you, for something only the person may press
  // again. Every page mounts this afresh on the way back.
  useEffect(() => {
    if (confirmedOnly()) notify({ message: "That's confirmed, but nothing has changed yet. Try again to finish." });
  }, []);
  return <Toaster theme={theme} position="bottom-center" closeButton duration={8000} />;
}
