import { writeFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// keep internal/webui/dist/.gitkeep so `go build` works on a fresh clone
const keepGitkeep = {
  name: 'keep-gitkeep',
  closeBundle() {
    writeFileSync(new URL('../internal/webui/dist/.gitkeep', import.meta.url), '')
  },
}

// The app is served under a secret, random base path, so every asset URL is
// relative ('./') and the API is called relative to the page ('api/...').
export default defineConfig({
  base: './',
  plugins: [vue(), keepGitkeep],
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      output: {
        manualChunks: { naive: ['naive-ui'], vue: ['vue'] },
      },
    },
  },
  server: {
    // `npm run dev` proxies API calls to a locally running checker:
    //   BASE_PATH=/c-dev/ LISTEN_ADDR=127.0.0.1:18090 go run ./cmd/checker
    proxy: { '/api': { target: 'http://127.0.0.1:18090/c-dev', changeOrigin: true } },
  },
})
