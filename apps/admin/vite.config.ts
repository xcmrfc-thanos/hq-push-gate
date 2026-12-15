import { fileURLToPath, URL } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const src = fileURLToPath(new URL("./src", import.meta.url));

// admin 仅内网/本机运行：dev 代理直连 notify(23023)/ai-query(23041)/biz(23026) 规避 CORS，
// 不经 APISIX（/internal/* 不出公网口径，docs/11 §1.1）。
export default defineConfig({
  plugins: [react()],
  resolve: { alias: [{ find: /^@\/(app|features|shared)\//, replacement: `${src}/$1/` }] },
  server: {
    port: 5175,
    proxy: {
      "/notify": { target: "http://127.0.0.1:23023", changeOrigin: true, rewrite: (p) => p.replace(/^\/notify/, "") },
      "/ai": { target: "http://127.0.0.1:23041", changeOrigin: true, rewrite: (p) => p.replace(/^\/ai/, "") },
      "/biz": { target: "http://127.0.0.1:23026", changeOrigin: true, rewrite: (p) => p.replace(/^\/biz/, "") },
    },
  },
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes("node_modules/react/") || id.includes("node_modules/react-dom/")) {
            return "react";
          }
        },
      },
    },
  },
});
