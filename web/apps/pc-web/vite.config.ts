import { fileURLToPath, URL } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const src = fileURLToPath(new URL("./src", import.meta.url));

export default defineConfig({
  plugins: [react()],
  // 分层别名：只允许 @/app/*、@/features/*、@/shared/*
  resolve: { alias: [{ find: /^@\/(app|features|shared)\//, replacement: `${src}/$1/` }] },
  server: {
    port: 23031,
    proxy: {
      // 开发期直连各服务（生产由 APISIX 统一路由）
      "/api/v1/ai": { target: "http://localhost:23041", changeOrigin: true }, // ai-query 独立端口，须排在 /api 之前
      "/api/v1/rum": { target: "http://localhost:23043", changeOrigin: true }, // rum-collector 独立端口，须排在 /api 之前
      "/api": { target: "http://localhost:23026", changeOrigin: true },
      "/ws": { target: "ws://localhost:23024", ws: true },
    },
  },
  build: {
    // react 运行时单独成块（长期缓存）；antd 由 Rollup 按路由自动拆分，klinecharts 随 K 线路由懒加载
    chunkSizeWarningLimit: 1000,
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
    name: "pc-web",
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
    restoreMocks: true,
  },
});
