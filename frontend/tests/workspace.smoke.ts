import { test, expect } from '@playwright/test'
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { AxeBuilder } from '@axe-core/playwright'

test('TaskService · полная карточка с материалами, журналом и веткой фичи', async ({
  page,
  context,
}) => {
  const button = (name: string) => page.getByRole('button', { name, exact: true })
  const form = page.getByRole('dialog')
  const field = (name: string) => form.getByLabel(new RegExp('^' + name + '(?:$|[^0-9])'))
  const observer = await context.newPage()
  const capture = async (name: string) => {
    if (!process.env.CAPTURE_DIR) return
    await page.evaluate(() => document.fonts.ready)
    await page.mouse.move(0, 0)
    await page.screenshot({
      path: process.env.CAPTURE_DIR + '/' + name + '.png',
      animations: 'disabled',
    })
  }
  const screen = async (mobile: boolean) => {
    await page.setViewportSize(mobile ? { width: 360, height: 800 } : { width: 1440, height: 940 })
    await expect
      .poll(() =>
        page.evaluate(() =>
          Array.from(document.querySelectorAll('dialog[open],article'))
            .map((el) => el.scrollWidth - el.clientWidth)
            .every((dx) => dx <= 1),
        ),
      )
      .toBeTruthy()
  }
  const source = Buffer.from(
    'Стенд Minecraft\nПервый тик после загрузки чанка нельзя использовать для измерений.',
  )
  const sha = createHash('sha256').update(source).digest('hex')
  const title = 'Определить формат данных для наковальни'
  const feature = 'Рецепты ковки'
  const criteria = 'Новые рецепты читаются без перезапуска\nСтарый формат загружается без потери данных'
  const body =
    'Добавить схему для **рецептов ковки**. Сохранять температуру и последовательность ударов в `recipe.json`.\n\n'
  await page.goto('/')
  await button('Новая задача').click()
  await button('Полный редактор').click()
  await button('Материалы').click()
  await expect(form.locator('input[type=file]')).toHaveCount(0)
  await expect(form).toContainText('Вложения')
  await form.getByRole('button', { name: 'Закрыть', exact: true }).click()
  await button('Исполнители').click()
  await expect(button('Развернуть вложения')).toBeEnabled({ timeout: 15000 })
  // The packaged panel permits same-origin assets. An inlined SVG works in
  // Vite development mode but disappears under the Backend's production CSP.
  const sky = await page.getByRole('main').evaluate(async (main) => {
    const background = Array.from(main.querySelectorAll('div'))
      .map((el) => getComputedStyle(el).backgroundImage)
      .find((value) => value.includes('/assets/valley-'))
    if (!background) return false
    const image = new Image()
    image.src = background.slice(5, -2)
    await image.decode()
    return image.naturalWidth > 0
  })
  expect(sky).toBe(true)
  await page.locator('header img, main img').evaluateAll(async (images) => {
    await Promise.all(images.map((image) => (image as HTMLImageElement).decode()))
  })
  await screen(true)
  await page.getByRole('region', { name: 'Модули Worker' }).evaluate((el) => el.scrollIntoView())
  await capture('modules-mobile')
  await button('Развернуть вложения').click()
  await expect(button('Отключить вложения')).toBeEnabled({ timeout: 10000 })
  await expect(button('Возобновить выдачу')).toBeVisible()
  await screen(false)
  await page.getByRole('heading', { name: 'Исполнители' }).scrollIntoViewIfNeeded()
  await capture('modules')
  await button('Задачи').click()
  await observer.goto('/')
  await page.goto('/')
  await button('Новая задача').click()
  await field('Название').fill(title)
  await field('Описание').fill(body)
  await field('Критерии приёмки').fill(criteria)
  await expect(button('Полный редактор')).toBeEnabled()
  await capture('quick')
  await screen(true)
  await capture('quick-mobile')
  await screen(false)
  await button('Полный редактор').press('Enter')
  await capture('editor')
  await screen(true)
  await capture('editor-mobile')
  await screen(false)
  await button('В черновики').click()
  await page.reload()
  await button('Новая задача').click()
  await button('Восстановить').click()
  await expect(field('Название')).toHaveValue(title)
  await expect(field('Критерии приёмки')).toHaveValue(criteria)
  await field('Описание').fill(
    body.repeat(60) +
      '| Этап | Файл |\n| --- | --- |\n| Схема | `recipe.json` |\n\n' +
      '<script>alert(1)</script> ![трекер](https://example.invalid/x) [код](javascript:alert(1))',
  )
  await button('Предпросмотр Markdown').click()
  await expect(form.getByRole('table').locator('code')).toHaveText('recipe.json')
  await expect(form.locator('img,script,a')).toHaveCount(0)
  await button('Исполнение').click()
  const kind = field('Тип задачи')
  await kind.click()
  await kind.locator('option[value="feature"]').click()
  await expect(kind).toHaveValue('feature')
  await field('Метки через запятую').fill('minecraft, кузница')
  await field('Ответственный').fill('Иван')
  await field('Область').fill('Аддон')
  await button('Чек-лист').click()
  await field('Новые пункты').fill(
    Array.from({ length: 120 }, (_, i) => 'Проверить совместимость рецепта №' + (i + 1)).join('\n'),
  )
  await button('Добавить пункты · 120').click()
  await field('Выполнено · 1').check()
  await field('Доказательство 1').fill('stand.log')
  await screen(true)
  await capture('checklist-mobile')
  await screen(false)
  await button('Планы и документы').click()
  await button('Добавить план').click()
  await field('Заголовок').fill('Переход на новую схему')
  await field('Содержание').fill('Поддержать совместимое чтение старых рецептов.')
  await field('Этапы').fill('Расширить парсер\nПроверить старые рецепты')
  await capture('plan')
  await button('Добавить документ').click()
  await field('Заголовок').fill('Профиль стенда')
  await field('Содержание').fill('Один мир без дополнительных модов.')
  await button('Материалы').click()
  const uploads: string[] = [],
    bindings: string[] = []
  await page.route('**/task-uploads', async (route) => {
    uploads.push(route.request().headers()['idempotency-key'])
    if (uploads.length === 1) {
      expect((await route.fetch()).ok()).toBeTruthy()
      await route.abort()
    } else await route.continue()
  })
  await page.route('**/tasks/full', async (route) => {
    if (!route.request().postDataJSON().attachments?.length) return route.continue()
    bindings.push(route.request().headers()['idempotency-key'])
    if (bindings.length === 1) {
      expect((await route.fetch()).ok()).toBeTruthy()
      await route.abort()
    } else await route.continue()
  })
  await field('Прикрепить файл').setInputFiles({
    name: 'stand.log',
    mimeType: 'text/plain',
    buffer: source,
  })
  await button('Сверить и повторить').click()
  await expect(form.getByText('SHA-256 ' + sha)).toBeVisible()
  await button('Фича и связи').click()
  await field('Фича').selectOption('+')
  await field('Имя фичи').fill(feature)
  await field('Ветка фичи').fill('work')
  await field('Дополнительные ордера').fill('stand')
  await field('Дополнительные ордера').press('Tab')
  await capture('feature-editor')
  const violations = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
    .analyze()
  expect(violations.violations.map((v) => [v.id, v.nodes.map((n) => n.failureSummary)])).toEqual([])
  await button('Создать задачу').click()
  await expect(form.getByRole('alert')).toContainText('Исход неизвестен')
  await expect(observer.getByRole('article')).toContainText('Чек-лист · 1 из 120')
  await expect(observer.getByRole('article')).toContainText(sha)
  await button('В черновики').click()
  await page.reload()
  await button('Новая задача').click()
  await button('Восстановить').click()
  await button('Сверить сохранение').click()
  await expect(form).toHaveCount(0)
  expect(uploads).toEqual([uploads[0], uploads[0]])
  expect(bindings).toEqual([bindings[0], bindings[0]])
  const article = page.getByRole('article')
  await expect(article.getByRole('table').locator('code')).toHaveText('recipe.json')
  await expect(article).toContainText('Чек-лист · 1 из 120')
  const event = page.waitForEvent('download')
  await button('Скачать stand.log').click()
  const download = await event
  expect(
    createHash('sha256')
      .update(await readFile(await download.path()))
      .digest('hex'),
  ).toBe(sha)
  await button('Изменить').click()
  await form.getByRole('button', { name: /Планы и документы/ }).click()
  await field('Содержание').fill('Совместимость проверить на отдельных мирах.')
  await form.getByRole('button', { name: /Материалы/ }).click()
  await field('Прикрепить файл').setInputFiles({
    name: 'second.log',
    mimeType: 'text/plain',
    buffer: Buffer.from('second file'),
  })
  await expect(form.getByText('second.log')).toBeVisible()
  const edits: string[] = []
  await page.route('**/workspace', async (route) => {
    if (!route.request().postDataJSON().attachments?.length) return route.continue()
    edits.push(route.request().headers()['idempotency-key'])
    if (edits.length === 1) {
      expect((await route.fetch()).ok()).toBeTruthy()
      await route.abort()
    } else await route.continue()
  })
  await button('Сохранить').click()
  await expect(form.getByRole('alert')).toContainText('Исход неизвестен')
  await button('Сверить сохранение').click()
  await expect(form).toHaveCount(0)
  expect(edits).toEqual([edits[0], edits[0]])
  await expect(article.getByRole('button', { name: 'Скачать second.log' })).toBeVisible()
  await button('Изменить').click()
  await form.getByRole('button', { name: /Материалы/ }).click()
  await button('Отвязать second.log').click()
  await button('Сохранить').click()
  await expect(article.getByRole('button', { name: 'Скачать second.log' })).toHaveCount(0)
  await article.locator('summary').filter({ hasText: 'Переход на новую схему' }).click()
  await button('Сравнить с предыдущей').click()
  await expect(article).toContainText('Совместимость проверить на отдельных мирах.')
  await expect(article).toContainText('Поддержать совместимое чтение старых рецептов.')
  await observer.evaluate(() => {
    Object.defineProperty(document, 'hidden', { value: true, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await article.locator('summary').filter({ hasText: 'Добавить запись' }).click()
  await article.getByLabel('Событие').selectOption('observation')
  await article.getByRole('combobox', { name: 'Ордер', exact: true }).selectOption('stand')
  await article
    .getByRole('combobox', { name: 'Материал', exact: true })
    .selectOption({ label: 'stand.log' })
  await article.getByLabel('Текст записи').fill('Пропустили первый тик после загрузки.')
  await button('Записать в журнал').click()
  await expect(article).toContainText('Пропустили первый тик после загрузки.')
  await observer.evaluate(() => {
    Reflect.deleteProperty(document, 'hidden')
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(observer.getByRole('article')).toContainText('Пропустили первый тик после загрузки.')
  await article.locator('summary').filter({ hasText: 'Добавить запись' }).click()
  await article.getByRole('button', { name: 'К ордеру stand' }).click()
  await article.getByRole('button', { name: 'Записи журнала' }).first().click()
  await expect(article).toContainText('Ордер stand')
  await article.getByRole('button', { name: 'К ордеру stand' }).click()
  await capture('journal')
  for (const [i, name] of ['Учесть температуру при ковке', 'Проверить механику на стенде'].entries()) {
    await button('Новая задача').click()
    await field('Название').fill(name)
    await field('Описание').fill(i ? 'Запустить сценарий ковки в новом и сохранённом мире.' : body)
    await field('Критерии приёмки').fill(
      i ? 'Рецепт сохраняется после перезапуска' : 'Удар при низкой температуре не меняет заготовку',
    )
    await button('Полный редактор').click()
    await button('Фича и связи').click()
    await field('Фича').selectOption({ label: feature + ' · work' })
    await expect(form.getByRole('combobox', { name: 'Шаг задачи' })).toHaveValue(String(i + 2))
    await button('Создать задачу').click()
    await expect(form).toHaveCount(0)
    await expect(article.getByRole('heading', { name })).toBeVisible()
  }
  await article.getByRole('button', { name: /2. Учесть/ }).click()
  await button('В очередь').click()
  await expect(article).toContainText('Ожидает проверки')
  await expect(page.getByRole('main')).toContainText('Ожидает проверки')
  await expect(article).toContainText('Ждём проверки и коммита шага 1')
  await capture('branch')
  await screen(true)
  await capture('branch-mobile')
  await screen(false)
  await button('Исполнители').click()
  await button('Отключить вложения').click()
  await expect(button('Развернуть вложения')).toBeEnabled()
  await button('Задачи').click()
  await expect(article).toContainText('Вложения отключены')
  await button('Исполнители').click()
  await page.getByLabel('Хранилище новых файлов').selectOption('artifacts')
  await button('Развернуть вложения').click()
  await expect(page.getByText('Источник новых файлов · Хранилище артефактов Worker')).toBeVisible()
  await button('Задачи').click()
  await expect(article).not.toContainText('Вложения отключены')
  await observer.reload()
  await expect(observer.getByRole('button', { name: /Учесть температуру/ }).first()).toBeVisible()
})

test('Настройки оператора видны в независимом браузере', async ({ page, browser, baseURL }) => {
  const second = await browser.newContext({ baseURL })
  try {
    await page.goto('/')
    const menu = (p: typeof page) => p.locator('#project-switcher')
    await menu(page).click()
    const mark = page.getByRole('button', { name: /^В избранное · / }).first()
    await mark.click()
    await page
      .getByRole('button', { name: /^Сделать проектом по умолчанию/ })
      .first()
      .click()
    await expect(page.getByRole('button', { name: /^Снять выбор по умолчанию/ }).first()).toBeEnabled()
    const device = await second.newPage()
    await device.goto('/')
    await menu(device).click()
    await expect(device.getByRole('button', { name: /^Убрать из избранного/ })).toHaveCount(1)
    await expect(device.getByRole('button', { name: /^Снять выбор по умолчанию/ })).toHaveCount(1)
    expect(await device.evaluate(() => localStorage.getItem('forge:projects:v1:api'))).toBeNull()
  } finally {
    await second.close()
  }
})
