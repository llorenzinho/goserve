import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The SPA is always served by goserve, in development too: `pnpm build:watch`
// rebuilds into dist/, which docker-compose mounts into the gateway container
// (spa.mode=local, cache_ttl=0). There is no Vite dev server and no proxy: the
// browser talks to the gateway exactly as in production.
export default defineConfig(({ mode }) => ({
  plugins: [react()],
  build: {
    outDir: "dist",
    // Hashed bundles under assets/: goserve caches them immutably for a year,
    // while index.html is always revalidated (no-cache).
    assetsDir: "assets",
    sourcemap: mode === "development",
    minify: mode !== "development",
    emptyOutDir: true,
  },
}));
