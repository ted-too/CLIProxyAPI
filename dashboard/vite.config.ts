import tailwindcss from "@tailwindcss/vite";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import viteReact from "@vitejs/plugin-react";
import { viteSingleFile } from "vite-plugin-singlefile";
import { defineConfig, loadEnv } from "vite-plus";

const IGNORED = [
  "dist",
  "node_modules",
  "bun.lock",
  "temp/**",
  "*.tsbuildinfo",
  "**/routeTree.gen.ts",
  // Installed from the Obsidian UI registry with the shadcn CLI; refreshed by
  // running it again.
  "src/components/analytics-dashboard/**",
  "src/components/block/**",
];

export default defineConfig(({ mode }) => {
  // HUB_URL is the hub the dev server forwards API calls to, for example
  // https://homelab-edge-1.example.ts.net:8317. The built page talks to the
  // hub that serves it.
  const env = loadEnv(mode, process.cwd(), "");
  const hub = env["HUB_URL"];
  return {
    plugins: [
      tanstackRouter({ target: "react", autoCodeSplitting: false }),
      tailwindcss(),
      viteReact(),
      // The hub serves its control panel as one file, management.html.
      viteSingleFile(),
    ],
    resolve: { tsconfigPaths: true },
    // The hub serves the page under /dashboard; the dev server does the same.
    base: "/dashboard/",
    build: { outDir: "dist", emptyOutDir: true },
    server: {
      port: 5317,
      strictPort: true,
      ...(hub
        ? {
            proxy: {
              "/v8": { target: hub, changeOrigin: true },
              "/v0": { target: hub, changeOrigin: true },
            },
          }
        : {}),
    },
    test: { environment: "node", include: ["src/**/*.test.ts"] },
    fmt: { ignorePatterns: IGNORED, sortPackageJson: {} },
    lint: {
      ignorePatterns: IGNORED,
      plugins: ["eslint", "oxc", "react", "unicorn", "typescript"],
      categories: { correctness: "warn", suspicious: "warn", perf: "warn" },
      rules: {
        "unicorn/no-array-sort": "off",
        "unicorn/consistent-function-scoping": "off",
        "oxc/no-map-spread": "off",
        "react-in-jsx-scope": "off",
        "react-hooks/exhaustive-deps": "off",
        "eslint/no-shadow": "off",
      },
      options: { reportUnusedDisableDirectives: "error", typeAware: false, typeCheck: false },
    },
  };
});
