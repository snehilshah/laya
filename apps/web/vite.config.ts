import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// Node global; declared locally so the app tsconfig needn't pull in @types/node.
declare const process: { env: Record<string, string | undefined> }

// start.sh exports these so the proxy follows the API ports.
const spotifyPort = process.env.SPOTIFY_PORT ?? '8080'
const deezerPort = process.env.DEEZER_PORT ?? '8081'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      '/api/spotify': { target: `http://localhost:${spotifyPort}`, changeOrigin: true },
      '/api/deemix': { target: `http://localhost:${deezerPort}`, changeOrigin: true },
    },
  },
})
