import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
// Build output goes where the Go binary embeds it (internal/web/dist). In dev,
// `vite` serves on :5173 and proxies /api to the Go backend on :8080.
export default defineConfig({
    plugins: [react()],
    build: {
        outDir: "../internal/web/dist",
        emptyOutDir: true,
    },
    server: {
        host: true, // expose on the local network (0.0.0.0), not just localhost
        proxy: {
            "/api": "http://localhost:8080",
        },
    },
});
