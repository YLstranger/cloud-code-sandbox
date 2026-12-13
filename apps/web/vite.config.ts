import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const server = {
  host: "127.0.0.1",
  port: 5173,
  strictPort: true,
  proxy: {
    "/api": { target: process.env.VITE_API_TARGET || "http://127.0.0.1:8080" },
  },
};

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server,
  preview: server,
  worker: { format: "es" },
});
