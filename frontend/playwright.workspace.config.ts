import { defineConfig } from '@playwright/test'
const origin = 'http://127.0.0.1:5187'
const backend = 'http://127.0.0.1:18171'
export default defineConfig({
  testDir: 'tests',
  testMatch: 'workspace.smoke.ts',
  timeout: 60000,
  use: {
    actionTimeout: 4500,
    baseURL: origin,
    viewport: { width: 1440, height: 940 },
    locale: 'ru-RU',
    screenshot: 'only-on-failure',
  },
  webServer: [
    {
      cwd: '../backend',
      timeout: 180000,
      command: 'sh ../frontend/tests/workspace-server.sh',
      gracefulShutdown: { signal: 'SIGTERM', timeout: 5000 },
      url: backend + '/api/v1/projects',
    },
    {
      command: 'npm run dev:api -- --port 5187 --strictPort --bypass-lock',
      env: { FORGE_PROXY: backend },
      url: origin,
    },
  ],
})
