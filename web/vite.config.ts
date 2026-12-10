import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { nimbusDemoBackendPlugin } from "./devMockPlugin";

export default defineConfig({
  plugins: [react(), tailwindcss(), nimbusDemoBackendPlugin()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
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
