import { defineConfig } from "vitest/config";

// 单测入口：测试与源码同目录 *.test.ts(x)，jsdom 环境。
// packages/* 为纯 TS 源码包；各 app 复用自身 vitest/vite 配置（含 @/ 别名与 react 去重）。
export default defineConfig({
  test: {
    projects: [
      {
        test: {
          name: "packages",
          include: ["packages/*/src/**/*.test.{ts,tsx}"],
          environment: "jsdom",
          restoreMocks: true,
        },
      },
      "apps/pc-web",
      "apps/h5",
      "apps/admin",
    ],
  },
});
