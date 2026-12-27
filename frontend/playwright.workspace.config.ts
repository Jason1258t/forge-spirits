import { defineConfig } from '@playwright/test'
const origin = 'http://127.0.0.1:5187'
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
      command: 'npm --prefix ../frontend run build && sh ../frontend/tests/workspace-server.sh',
      gracefulShutdown: { signal: 'SIGTERM', timeout: 5000 },
      url: origin + '/api/v1/projects',
    },
  ],
})
