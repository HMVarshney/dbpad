import { defineConfig } from "vite";
import preact from "@preact/preset-vite";

const serverPort = process.env.DBPAD_PORT ?? 7457;

export default defineConfig({
  base: "./",
  plugins: [preact()],
  build: { outDir: "dist", emptyOutDir: true, chunkSizeWarningLimit: 1500 },
  server: {
    proxy: { "/api": `http://127.0.0.1:${serverPort}` },
  },
});
