import { test, expect, type Page } from '@playwright/test'

const button = (p: Page, name: string | RegExp) =>
  p.getByRole('button', { name, exact: typeof name === 'string' })
const trigger = (p: Page) => button(p, /^Проект · /)
const rows = (p: Page) => p.getByRole('group', { name: 'Проекты' }).locator('button[aria-current]')

test('проекты · избранное, поиск и выбор по умолчанию не меняют открытый проект', async ({ page }) => {
  await page.goto('/')
  await trigger(page).click()
  await button(page, 'В избранное · Orbit Store').click()
  await button(page, 'Сделать проектом по умолчанию · Website').click()
  await expect(trigger(page)).toHaveText('Orbit Store')
  await page.reload()
  await expect(trigger(page)).toHaveText('Website')
  await trigger(page).click()
  await button(page, /^Избранное/).click()
  await expect(rows(page)).toHaveText(['Orbit Store'])
  await button(page, 'Убрать из избранного · Orbit Store').click()
  await expect(page.getByText(/Нажмите звезду/)).toBeVisible()
  await button(page, /^Проекты /).click()
  const search = page.getByLabel('Поиск проектов')
  await search.fill('AtLas')
  await expect(rows(page)).toHaveText(['Atlas API'])
  await search.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(trigger(page)).toHaveText('Atlas API')
  await trigger(page).click()
  await button(page, 'Снять выбор по умолчанию · Website').click()
  await page.reload()
  await expect(trigger(page)).toHaveText('Orbit Store')
})
test('проекты · перетаскивание и клавиатура, недавние сохраняют ручной порядок', async ({ page }) => {
  await page.goto('/')
  await trigger(page).click()
  const handle = button(page, 'Переместить · Atlas API')
  await handle.dragTo(button(page, 'Переместить · Orbit Store'))
  await expect(rows(page).first()).toHaveText('Atlas API')
  await handle.press('ArrowDown')
  await expect(rows(page).nth(1)).toHaveText('Atlas API')
  await button(page, 'Website').click()
  await trigger(page).click()
  await button(page, 'Design Studio').click()
  await trigger(page).click()
  await button(page, 'Недавние').click()
  await expect(rows(page).first()).toHaveAccessibleName('Design Studio')
  await expect(rows(page).nth(1)).toHaveAccessibleName('Website')
  await expect(handle).toHaveCount(0)
  await page.reload()
  await trigger(page).click()
  await expect(rows(page).first()).toHaveAccessibleName('Design Studio')
  await button(page, 'Мой порядок').click()
  await expect(rows(page).nth(1)).toHaveText('Atlas API')
})
test('проекты · отмена перетаскивания и повреждённые настройки', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('forge:projects:v1:demo:live', '{'))
  await page.goto('/')
  await trigger(page).click()
  await button(page, 'Переместить · Orbit Store').hover()
  await page.mouse.down()
  await button(page, 'Переместить · Atlas API').hover({ force: true })
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await expect(rows(page).first()).toHaveText('Orbit Store')
  await page.keyboard.press('Escape')
  await expect(trigger(page)).toBeFocused()
})
test('вход · интерактивная демонстрация не отправляет логин или пароль', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 })
  const writes: string[] = []
  page.on('request', (r) => {
    if (r.method() === 'POST') writes.push(r.url())
  })
  await page.goto('/login')
  await expect(page.getByLabel('Пароль', { exact: true })).toHaveAttribute('readonly', '')
  await button(page, 'Показать пароль').click()
  await expect(page.locator('#password')).toHaveAttribute('type', 'text')
  await button(page, 'Скрыть пароль').click()
  await button(page, 'Зажечь огонёк').click()
  await expect(page.locator('.spirit svg > path')).toHaveCount(16)
  await button(page, 'Войти в демо').click()
  await expect(trigger(page)).toHaveText('Orbit Store')
  expect(new URL(page.url()).search).toBe('')
  expect(writes).toEqual([])
})

test('проект из архива не открывается при входе, настройки не пишутся в API', async ({ page }) => {
  const writes: string[] = []
  await page.setViewportSize({ width: 320, height: 680 })
  const items = Array.from({ length: 20 }, (_, i) => ({
    projectId: 'p' + i,
    name: 'Проект ' + i,
    archive: { archived: i === 0, revision: '1' },
  }))
  await page.addInitScript(() =>
    localStorage.setItem(
      'forge:projects:v1:api',
      JSON.stringify({
        home: 'p0',
        favorites: ['p0', 'p14', 'missing'],
        order: ['p0', 'p14', 'p8', 'missing'],
      }),
    ),
  )
  await page.routeWebSocket('**/api/v1/events', (ws) =>
    ws.onMessage((m) => ws.send(JSON.stringify({ ...JSON.parse(String(m)), type: 'ready' }))),
  )
  await page.route('**/api/v1/**', (r) => {
    const req = r.request()
    if (req.method() !== 'GET') writes.push(req.method())
    return r.fulfill({
      json: new URL(req.url()).pathname.endsWith('/projects')
        ? { items, nextCursor: null }
        : { items: [], cursor: 'p0', nextCursor: null },
    })
  })
  await page.goto('http://127.0.0.1:5189')
  await expect(trigger(page)).toHaveText('Проект 1')
  await trigger(page).click()
  const popup = page.getByRole('group', { name: 'Проекты' })
  await expect(popup).toBeInViewport({ ratio: 1 })
  expect(await popup.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThan(2)
  await expect(rows(page).first()).toHaveText('Проект 14')
  const handle = button(page, 'Переместить · Проект 14')
  await handle.hover()
  const list = handle.locator('../..')
  const box = await list.boundingBox()
  if (!box) throw new Error('Список проектов скрыт')
  const height = await list.evaluate((el) => el.scrollHeight)
  await page.mouse.down()
  await page.mouse.move(box.x + 14, box.y + box.height + 35)
  await expect.poll(() => list.evaluate((el) => el.scrollTop + el.clientHeight)).toBe(height)
  await page.mouse.up()
  await expect(rows(page).last()).toHaveText('Проект 14')
  await button(page, /Избранное/).click()
  await expect(rows(page)).toHaveText(['Проект 14'])
  await button(page, 'Сделать проектом по умолчанию · Проект 14').click()
  await button(page, 'Архив · 1').click()
  await expect(button(page, 'Вернуть Проект 0')).toBeVisible()
  expect(writes).toEqual([])
})
