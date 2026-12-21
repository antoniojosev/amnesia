import { defineConfig } from 'vite';
import solid from 'vite-plugin-solid';

// En desarrollo, la API y los WebSocket van al daemon local.
export default defineConfig({
  plugins: [solid()],
  build: { outDir: 'dist', emptyOutDir: true, target: 'es2022' },
  server: {
    port: 5810,
    proxy: {
      '/api': { target: 'http://127.0.0.1:9810', ws: true },
      '/h': { target: 'http://127.0.0.1:9810', ws: true },
    },
  },
});
