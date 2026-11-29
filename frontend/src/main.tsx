import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter } from "react-router-dom";
import { HintProvider } from "@/fog-ui/fog/hint";
import App from "./App";
import Toasts from "./components/Toasts";
import { installTrail } from "./lib/clientTrail";
import "./index.css";

// Before anything renders, so the trail holds the first error too.
installTrail();

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { retry: 1, refetchOnWindowFocus: false },
  },
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <HintProvider>
          <App />
          <Toasts />
        </HintProvider>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
