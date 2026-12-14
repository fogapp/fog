import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath } from "node:url";

// Builds into internal/ui/dist/app so go:embed picks it up. The app/
// subdirectory (gitignored) is what emptyOutDir wipes; the tracked
// placeholder at dist/index.html is never touched by a build.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  // fog-ui components import each other as @/fog-ui/… (the alias every fog app has).
  resolve: { alias: [{ find: "@", replacement: fileURLToPath(new URL("./src", import.meta.url)) }, { find: /^cn$/, replacement: fileURLToPath(new URL("./src/fog-ui.cn.ts", import.meta.url)) }] },
  build: {
    outDir: "../internal/ui/dist/app",
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: process.env.API_TARGET || "http://localhost:8080",
        changeOrigin: true,
        ws: true,
        // fogd rejects mutating /api requests whose Origin doesn't match
        // its own host. changeOrigin only rewrites Host, so a browser on
        // the dev port would 403 on every POST; send the target as Origin.
        configure: (proxy, options) => {
          proxy.on("proxyReq", (proxyReq, req) => {
            if (req.headers.origin) proxyReq.setHeader("origin", String(options.target));
          });
        },
      },
      // Profile pictures are served by fogd from its own origin.
      "/avatar": { target: process.env.API_TARGET || "http://localhost:8080", changeOrigin: true },
    },
  },
});
