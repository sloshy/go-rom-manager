import { defineConfig } from 'vite'
import solid from 'vite-plugin-solid'

export default defineConfig({
  plugins: [solid()],
  build: {
    target: 'es2020',
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      // Keep the browser's Host header (the string shorthand rewrites it),
      // or the server's cross-origin check can reject the page's writes.
      '/api': { target: 'http://localhost:8080', changeOrigin: false },
    },
  },
})
