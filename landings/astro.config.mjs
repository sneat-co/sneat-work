// @ts-check
import { defineConfig } from "astro/config";
import sitemap from "@astrojs/sitemap";

// https://astro.build/config
export default defineConfig({
  // Apex custom domain: no repo-name base path needed.
  // Used for canonical URLs, Open Graph URLs, and the generated sitemap.
  site: "https://sneat.work",
  output: "static",
  outDir: "./dist",
  integrations: [sitemap()],
});
