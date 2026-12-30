import { test, expect } from '@playwright/test'

test('Архив проектов сохраняется после перезагрузки и позволяет вернуть последний проект', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 680 })
  const project = { projectId: 'example', name: 'example', archive: { archived: false, revision: '1' } }
  let writes = 0
  await page.routeWebSocket('**/api/v1/events', (ws) =>
    ws.onMessage((m) => ws.send(JSON.stringify({ ...JSON.parse(String(m)), type: 'ready' }))),
  )
  await page.route('**/api/v1/**', (r) => {
    const req = r.request()
    const path = new URL(req.url()).pathname.slice(7)
    if (path === '/projects') return r.fulfill({ json: { items: [project], nextCursor: null } })
    if (path === '/projects/example/archive') {
      expect(req.method()).toBe('PUT')
      expect(req.headers()['if-match']).toBe('"' + project.archive.revision + '"')
      expect(req.headers()['idempotency-key']).toBeTruthy()
      writes++
      project.archive = { archived: req.postDataJSON().archived, revision: String(writes + 1) }
      return r.fulfill({ json: project.archive })
    }
    return r.fulfill({ json: { items: [], cursor: 'p0', nextCursor: null } })
  })
  const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
  await page.goto('http://127.0.0.1:5189')
  await click('Проект · example')
  await expect(page.getByRole('group', { name: 'Проекты' })).toBeInViewport({ ratio: 1 })
  await page.keyboard.press('Escape')
  await expect(page.getByRole('group', { name: 'Проекты' })).toBeHidden()
  await click('Проект · example')
  await click('Архивировать проект')
  await click('Отмена')
  expect(writes).toBe(0)
  await expect(page.getByRole('button', { name: 'Архивировать проект' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('group', { name: 'Проекты' })).toBeHidden()
  await click('Проект · example')
  await click('Архивировать проект')
  await click('В архив')
  await expect(page.getByText('Все проекты в архиве')).toBeVisible()
  await page.reload()
  await click('Проект · Архив')
  await click('Вернуть example')
  await expect(page.getByRole('button', { name: 'Проект · example', exact: true })).toHaveText('example')
  expect(writes).toBe(2)
})
