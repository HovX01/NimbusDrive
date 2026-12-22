import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";
import { nimbusDemoBackendPlugin } from "./devMockPlugin.ts";

// Unique per build: use an explicit id or commit when provided, otherwise
// generate a timestamp + random suffix. Injected into index.html and the JS
// bundle so every deploy is distinguishable from cached copies.
const rawBuildId = process.env.NIMBUS_BUILD_ID || process.env.SOURCE_COMMIT || "";
const buildId =
  rawBuildId.replace(/[^a-zA-Z0-9._-]/g, "").slice(0, 16) ||
  `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;

function nimbusBuildIdPlugin(): Plugin {
  return {
    name: "nimbus-build-id",
    transformIndexHtml(html) {
      return html.replace(
        "</head>",
        `    <meta name="nimbus-build" content="${buildId}" />\n  </head>`,
      );
    },
  };
}

export default defineConfig({
  define: {
    __BUILD_ID__: JSON.stringify(buildId),
  },
  plugins: [react(), tailwindcss(), nimbusBuildIdPlugin(), nimbusDemoBackendPlugin()],
  resolve: {
    alias: {
      "@": path.resolve(import.meta.dirname, "./src"),
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://localhost:9090",
      "/health": "http://localhost:9090",
    },
  },
});
