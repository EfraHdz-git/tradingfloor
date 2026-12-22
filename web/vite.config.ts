import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Built into internal/site/app/dist and embedded in the Go binary; served at /app/.
export default defineConfig({
  base: "/app/",
  plugins: [react()],
  build: { outDir: "../internal/site/app/dist", emptyOutDir: true, sourcemap: false },
  server: { proxy: { "/api": "http://127.0.0.1:8080", "/signin": "http://127.0.0.1:8080" } },
});
