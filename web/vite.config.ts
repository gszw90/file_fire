import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import type { ClientRequest, IncomingMessage } from "node:http";
import type { ProxyOptions } from "vite";

const devPort = 5173;
const devOrigin = `http://localhost:${devPort}`;
const backend = "http://127.0.0.1:8080";
const proxy: ProxyOptions = {
  target: backend,
  configure(server) {
    const forwardOrigin = (
      outgoing: ClientRequest,
      incoming: IncomingMessage,
    ) => {
      if (incoming.headers.origin === devOrigin) {
        outgoing.setHeader("Origin", backend);
      }
    };
    server.on("proxyReq", forwardOrigin);
    server.on("proxyReqWs", forwardOrigin);
  },
};

export default defineConfig({
  plugins: [react()],
  build: { target: "es2022", outDir: "dist" },
  server: {
    host: "localhost",
    port: devPort,
    strictPort: true,
    proxy: {
      "/api": proxy,
      "/ws": { ...proxy, ws: true },
    },
  },
  test: { include: ["tests/**/*.test.ts"], environment: "node" },
});
