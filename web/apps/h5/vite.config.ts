import { fileURLToPath, URL } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const src = fileURLToPath(new URL("./src", import.meta.url));

export default defineConfig(({ command }) => ({
  // 生产与 pc 同域部署在 /h5/ 下（deploy/web/Caddyfile）；开发服务器仍在根路径
  base: command === "build" ? "/h5/" : "/",
  plugins: [react()],
  resolve: { alias: [{ find: /^@\/(app|features|shared)\//, replacement: `${src}/$1/` }] },
  server: {
    port: 23032,
    proxy: {
      "/api/v1/ai": { target: "http://localhost:23041", changeOrigin: true }, // ai-query 独立端口，须排在 /api 之前
      "/api/v1/rum": { target: "http://localhost:23043", changeOrigin: true }, // rum-collector 独立端口
      "/api": { target: "http://localhost:23026", changeOrigin: true },
      "/ws": { target: "ws://localhost:23024", ws: true },
    },
  },
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (
            id.includes("node_modules/react/") ||
            id.includes("node_modules/react-dom/") ||
            id.includes("node_modules/react-router")
          ) {
            return "react";
          }
        },
      },
    },
  },
  test: {
    name: "h5",
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
    restoreMocks: true,
  },
}));
