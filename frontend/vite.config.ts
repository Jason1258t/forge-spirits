import { readFile } from 'node:fs/promises'
import type { Plugin } from 'vite'

import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
export default defineConfig(({ mode }) => ({
  cacheDir: 'node_modules/.vite-' + mode,
  plugins: [react(), mode === 'demo' && loginPreview()],
  server: {
    host: '127.0.0.1',
    fs: { allow: ['.', '../contracts/fixtures'] },
    proxy: process.env.FORGE_PROXY
      ? { '/api/v1': { target: process.env.FORGE_PROXY, ws: true } }
      : undefined,
  },
  test: { include: ['tests/**/*.test.ts'] },
}))

// Use the Viewer template with read-only sample values. No authentication or POST in the demo.
function loginPreview(): Plugin {
  const fonts = 'node_modules/@fontsource-variable/manrope/files/manrope-'
  const web = '../deploy/linux/viewer/web/'
  const files = new Map([
    ['/auth/login.css', [web + 'login.css', 'text/css']],
    ['/auth/login.js', [web + 'login.js', 'text/javascript']],
    ['/auth/spirit.svg', ['src/spirit.svg', 'image/svg+xml']],
    ['/auth/sky.svg', ['src/sky.svg', 'image/svg+xml']],
    ['/auth/manrope.woff2', [fonts + 'latin-wght-normal.woff2', 'font/woff2']],
    ['/auth/cyrillic.woff2', [fonts + 'cyrillic-wght-normal.woff2', 'font/woff2']],
  ])
  return {
    name: 'forge-login-preview',
    apply: 'serve',
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        const path = req.url?.split('?')[0] ?? ''
        if (req.method !== 'GET' || (path !== '/login' && !files.has(path))) return next()
        try {
          const asset = files.get(path)
          if (asset) {
            res.setHeader('Content-Type', asset[1])
            res.end(await readFile(asset[0]))
            return
          }
          const html = await readFile(web + 'login.html', 'utf8')
          res.setHeader('Content-Type', 'text/html; charset=utf-8')
          res.setHeader(
            'Content-Security-Policy',
            "default-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'",
          )
          res.end(
            html
              .replace(/{{if \.}}.*{{end}}/, '')
              .replace('method="post" action="/auth/login"', 'method="get" action="/"')
              .replace('name="username"', 'readonly')
              .replace('name="password"', 'readonly value="demo1234"')
              .replace('Войти ', 'Войти в демо '),
          )
        } catch (error) {
          next(error)
        }
      })
    },
  }
}
