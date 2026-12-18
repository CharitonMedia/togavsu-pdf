import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// Togavsu: `vite build --mode togavsu` builds the Togavsu module UI, served by
// the module at /m/pdf/app/ into its own folder; every other mode is unchanged.
export default defineConfig(({ mode }) => ({
  ...(mode === "togavsu"
    ? { base: "/m/pdf/app/", build: { outDir: "dist-togavsu" } }
    : {}),
  plugins: [react()],
  resolve: {
    alias: {
      "@raiopdf/engine-api": fileURLToPath(
        new URL("../../packages/engine-api/src/index.ts", import.meta.url),
      ),
      "@raiopdf/engine-local": fileURLToPath(
        new URL("../../packages/engine-local/src/index.ts", import.meta.url),
      ),
      "@raiopdf/engine-pdf-lib": fileURLToPath(
        new URL("../../packages/engine-pdf-lib/src/index.ts", import.meta.url),
      ),
      "@raiopdf/rules/node": fileURLToPath(
        new URL("../../packages/rules/src/node.ts", import.meta.url),
      ),
      "@raiopdf/rules": fileURLToPath(
        new URL("../../packages/rules/src/index.ts", import.meta.url),
      ),
      "@raiopdf/engine-sidecar": fileURLToPath(
        new URL("../../packages/engine-sidecar/src/index.ts", import.meta.url),
      ),
      "@raiopdf/help-content": fileURLToPath(
        new URL("../../packages/help-content/dist/index.ts", import.meta.url),
      ),
    },
  },
}));
