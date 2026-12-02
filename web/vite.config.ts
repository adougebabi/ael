import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";

// The build is embedded into the ael binary (internal/webui). In development,
// API calls go to a local `ael server start`.
export default defineConfig({
  plugins: [vue()],
  build: { outDir: "../internal/webui/dist", emptyOutDir: true },
  server: { proxy: { "/api": "http://127.0.0.1:7340" } },
});
