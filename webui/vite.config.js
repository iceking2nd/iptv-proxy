import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  base: '/',
  plugins: [vue()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsDir: 'assets',
    sourcemap: false,
    target: 'es2020'
  },
  server: {
    host: '0.0.0.0',
    port: 5173,
    proxy: {
      '/status': {
        target: 'http://127.0.0.1:4022',
        ws: true,
        changeOrigin: true
      }
    }
  }
})
