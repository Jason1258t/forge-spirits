import { expect, test, type Locator } from '@playwright/test'

// Use the actual popup, not selectOption(), to catch native picker and clipping regressions.
async function openPicker(field: Locator) {
  await field.click()
  await expect.poll(() => field.evaluate((el) => el.matches(':open'))).toBe(true)
  await expect
    .poll(() => field.evaluate((el) => getComputedStyle(el, '::picker(select)').opacity))
    .toBe('1')
  expect(
    await field.evaluate((el) => getComputedStyle(el, '::picker(select)').backdropFilter),
  ).toContain('blur(')
  const current = field.locator('option:checked')
  await expect(current).toBeInViewport({ ratio: 1 })
  await expect(current).toHaveCSS('border-radius', '8px')
}
test('фильтр и выбор попытки открываются поверх рабочей области', async ({ page }) => {
  await page.goto('/')
  const filter = page.getByLabel('Фильтр задач')
  await openPicker(filter)
  await expect(filter.locator('option').last()).toBeInViewport({ ratio: 1 })
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(filter).toHaveValue('running')
  const attempt = page.getByLabel('Попытка', { exact: true })
  await openPicker(attempt)
  await attempt.locator('option').last().click()
  await expect(page.getByText('Архив сессии')).toBeVisible()
})
test('список в диалоге на телефоне сохраняет выбор и закрывается отдельно от формы', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 680 })
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto('/')
  await page.getByRole('button', { name: 'Включить светлую тему' }).click()
  await openPicker(page.getByLabel('Сценарий демо'))
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Подключения', exact: true }).click()
  await page.getByRole('button', { name: 'Добавить подключение', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const format = dialog.getByRole('combobox', { name: 'Формат API' })
  await openPicker(format)
  expect(
    await format.evaluate((el) => getComputedStyle(el, '::picker(select)').transitionDuration),
  ).toBe('0s')
  await format.locator('option', { hasText: 'OpenAI Responses' }).click()
  await expect(format).toHaveValue('openai-responses')
  await openPicker(format)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeVisible()
  await expect(format).toBeFocused()
  await expect(format).toHaveValue('openai-responses')
})
