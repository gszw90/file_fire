import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
export default defineConfig({
  plugins: [react()],
  build: { target: "es2022", outDir: "dist" },
  server: {
    host: "localhost",
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": { target: "http://127.0.0.1:8080", changeOrigin: false },
      "/ws": { target: "http://127.0.0.1:8080", ws: true, changeOrigin: false },
    },
  },
  test: { include: ["tests/**/*.test.ts"], environment: "node" },
});
