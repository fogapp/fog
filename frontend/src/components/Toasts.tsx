// The app's one toast stack (fog-ui's sonner Toaster), in fog's current
// light or dark: fog switches theme itself, so the toaster is told rather
// than left to follow the system.

import { Toaster } from "@/fog-ui/fog/toaster";
import { useTheme } from "../theme";

export default function Toasts() {
  const { theme } = useTheme();
  return <Toaster theme={theme} position="bottom-center" closeButton duration={8000} />;
}
