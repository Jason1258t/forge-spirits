// Run from the repository root with a built API panel and forge-backend-shared.
const { chromium, expect } = require('../frontend/node_modules/@playwright/test')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const http = require('node:http')
const { once } = require('node:events')
const assert = require('node:assert/strict')
async function run() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'forge-pools-'))
  const fixtureKey = 'fixture-only-provider-key'
  const models = Array.from({ length: 30 }, (_, i) => ({
    id: 'vendor/model-' + String(i).padStart(2, '0'),
    owned_by: 'vendor',
    context_length: 32768,
    max_output_tokens: 4096,
  }))
  let calls = 0,
    catalogs = 0
  const server = http
    .createServer((req, res) => {
      res.setHeader('content-type', 'application/json')
      assert.equal(req.headers.authorization, 'Bearer ' + fixtureKey)
      if (req.method === 'GET') {
        assert.match(req.url, /^\/(one|two)\/v1\/models$/)
        catalogs++
        res.end(JSON.stringify({ data: models }))
      } else {
        assert.equal(req.url, '/one/v1/chat/completions')
        calls++
        if (calls === 2) res.writeHead(429)
        res.end(JSON.stringify({ choices: [{ message: { content: 'OK' } }] }))
      }
    })
    .listen(0, '127.0.0.1')
  await once(server, 'listening')
  const local = http.createServer().listen(0, '127.0.0.1')
  await once(local, 'listening')
  const addr = '127.0.0.1:' + local.address().port
  local.close()
  const child = spawn(
    process.argv[2],
    [
      '-local-user',
      '-listen',
      addr,
      '-init-project',
      'fixture',
      '-data-dir',
      dir,
      '-connections',
      path.join(dir, 'library.db'),
      '-static-dir',
      path.resolve('frontend/dist'),
    ],
    {
      env: { ...process.env, FS_EGRESS_FILE: '' },
      stdio: ['ignore', 'pipe', 'inherit'],
    },
  )
  let browser
  try {
    await Promise.race([
      once(child.stdout, 'data'),
      once(child, 'exit').then(() => {
        throw Error('Backend stopped')
      }),
    ])
    browser = await chromium.launch()
    const page = await browser.newPage({
      viewport: { width: 1380, height: 850 },
    })
    page.setDefaultTimeout(6000)
    const button = (name) => page.getByRole('button', { name, exact: true })
    const provider = (name) => page.getByRole('article', { name, exact: true })
    await page.goto('http://' + addr)
    await button('Подключения').click()
    for (const [name, id] of [
      ['NVIDIA', 'one'],
      ['Sybil', 'two'],
    ]) {
      await button('Добавить подключение').click()
      await page
        .getByLabel('Адрес API')
        .fill('http://127.0.0.1:' + server.address().port + '/' + id + '/v1')
      await page.getByLabel('API-ключ', { exact: true }).fill(fixtureKey)
      await page.getByLabel('Название', { exact: true }).fill(name)
      await button('Загрузить модели').click()
      await expect(provider(name)).toContainText('30')
    }
    assert.equal(catalogs, 2)
    assert.equal(calls, 0)
    await expect(page.getByRole('article')).toHaveCount(2)
    assert.equal(
      await page.evaluate(
        (k) => JSON.stringify(localStorage).includes(k) || document.body.innerText.includes(k),
        fixtureKey,
      ),
      false,
    )
    const one = provider('NVIDIA')
    await one.locator('button[aria-expanded]').click()
    await expect(one.getByText(/^vendor\/model-/)).toHaveCount(30)
    await expect(one).toContainText('В каталоге')
    const admission = one.getByRole('switch', {
      name: 'Допуск vendor/model-29',
    })
    await admission.click()
    await expect(admission).toHaveAttribute('aria-checked', 'false')
    const refreshed = page.waitForResponse((r) => r.url().endsWith('/sync') && r.status() === 200)
    await one.getByRole('button', { name: 'Проверить каталог' }).click()
    await refreshed
    await expect(one.getByRole('button', { name: 'Проверить каталог' })).toBeEnabled()
    await expect(admission).toHaveAttribute('aria-checked', 'false')
    await one.getByRole('button', { name: 'Тест генерации' }).click()
    await page.getByLabel('Лимит запросов').fill('3')
    await button('Запустить проверку').click()
    await expect(page.getByRole('dialog')).toContainText('Проверено 2 из 3')
    await page.keyboard.press('Escape')
    await expect(one).toContainText('429')
    assert.equal(calls, 2)
    if (process.env.CAPTURE) {
      await page.getByRole('main').evaluate((el) => (el.scrollTop = 0))
      await page.mouse.move(0, 0)
      await page.screenshot({
        path: path.join(process.env.CAPTURE, 'pools.png'),
        animations: 'disabled',
      })
    }
    await page.setViewportSize({ width: 375, height: 812 })
    await page.getByRole('searchbox').fill('model-07')
    await expect(page.getByText(/^vendor\/model-/)).toHaveCount(2)
    for (const target of [page.getByRole('main'), one])
      assert.ok(await target.evaluate((e) => e.scrollWidth <= e.clientWidth + 1))
    if (process.env.CAPTURE)
      await page.screenshot({
        path: path.join(process.env.CAPTURE, 'pools-mobile.png'),
      })
    await page.getByRole('searchbox').fill('')
    await button('Маршруты').click()
    await button('Добавить маршрут').click()
    await page.getByLabel('ID маршрута').fill('cloud')
    const addGateway = page.getByLabel('Добавить шлюз')
    await addGateway.selectOption({ label: 'NVIDIA' })
    await addGateway.selectOption({ label: 'Sybil' })
    await page.getByLabel('Минимальный тир ведущего').selectOption('S')
    const delegate = page.getByLabel('Делегировать шаги по тирам')
    await expect(delegate).not.toBeChecked()
    await delegate.check()
    await button('Сохранить маршрут').click()
    for (const id of ['cloud', 'nvidia', 'sybil'])
      await expect(page.getByRole('article', { name: 'Маршрут ' + id, exact: true })).toBeVisible()
    const cloud = provider('Маршрут cloud')
    await expect(cloud).toContainText('Субагенты по тирам')
    await cloud.getByRole('button', { name: 'Изменить маршрут' }).click()
    await expect(delegate).toBeChecked()
    await page.keyboard.press('Escape')
    const single = provider('Маршрут sybil')
    await single.getByRole('button', { name: 'Изменить маршрут' }).click()
    await expect(delegate).not.toBeChecked()
    await delegate.check()
    await button('Сохранить маршрут').click()
    await expect(single).toContainText('Субагенты по тирам')
    await button('Добавить маршрут').click()
    await page.getByLabel('Выбор моделей').selectOption('fixed')
    await page.getByLabel('ID маршрута').fill('provider-route')
    const scope = page.getByLabel('Шлюз исполнителя')
    await scope.selectOption({ label: 'NVIDIA' })
    await page.getByLabel('Поиск по шлюзу и модели').fill('model-07')
    const choice = page.getByLabel('Добавить в цепочку')
    const options = choice.locator('option').filter({ hasText: 'NVIDIA' })
    await expect(options).toHaveCount(1)
    await expect(choice.locator('option').filter({ hasText: 'Sybil' })).toHaveCount(0)
    await choice.selectOption(await options.first().getAttribute('value'))
    await button('Сохранить маршрут').click()
    await expect(page.getByRole('article', { name: 'Маршрут provider-route' })).toContainText(
      'vendor/model-07',
    )
    await button('Матрица моделей').click()
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(60)
    await expect(page.getByRole('table')).toContainText('429')
    const order = page.getByLabel('Сортировка моделей')
    await order.selectOption('tokensPerSecond')
    await expect(page.getByRole('table').locator('tbody')).toHaveCount(1)
    await expect(page.getByRole('table')).toContainText('NVIDIA')
    await expect(page.getByRole('table')).toContainText('Sybil')
    await expect(page.getByRole('table')).not.toContainText('Рабочие вызовы')
    await order.selectOption('tier')
    const matrixRoute = page.getByLabel('Маршрут матрицы')
    await matrixRoute.selectOption('sybil')
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(30)
    await expect(page.getByRole('table')).not.toContainText('NVIDIA')
    await matrixRoute.selectOption('cloud')
    await expect(page.getByRole('table').locator('tbody')).toHaveCount(1)
    await expect(page.getByRole('table')).toContainText('NVIDIA')
    await expect(page.getByRole('table')).toContainText('Sybil')
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(60)
    await scope.selectOption({ label: 'NVIDIA' })
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(30)
    await expect(page.getByRole('table')).not.toContainText('Sybil')
    for (const width of [320, 375, 720]) {
      await page.setViewportSize({ width, height: 812 })
      for (const field of [
        'Шлюз исполнителя',
        'Фильтр по тиру',
        'Сортировка моделей',
        'Состояние каталога',
      ]) {
        const box = await page.getByLabel(field).boundingBox()
        assert.ok(box.width >= 135 && box.height < 72)
      }
    }
    const picker = page.getByLabel('Тир · vendor/model-00', { exact: true })
    await picker.selectOption('S')
    await expect(picker).toHaveValue('S')
    await expect(page.getByRole('table')).toContainText('Архитектура')
    await page.getByLabel('Фильтр по тиру').selectOption('S')
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(1)
    await page.getByLabel('Фильтр по тиру').selectOption('')
    await page.getByLabel('Сортировка моделей').selectOption('availability')
    await button('Только с ответом').click()
    await expect(page.getByRole('table').getByText(/^vendor\/model-/)).toHaveCount(1)
    await expect(page.getByRole('table')).toContainText('vendor/model-00')
    await button('Маршруты').click()
    await button('Добавить маршрут').click()
    await page.getByLabel('Выбор моделей').selectOption('fixed')
    await page.getByLabel('ID маршрута').fill('advisor')
    await scope.selectOption({ label: 'NVIDIA' })
    await page.getByLabel('Делегировать шаги по тирам').check()
    await expect(choice.locator('option:enabled')).toHaveCount(1)
    await choice.selectOption(await choice.locator('option:enabled').getAttribute('value'))
    await button('Сохранить маршрут').click()
    await expect(page.getByRole('article', { name: 'Маршрут advisor' })).toContainText(
      'Субагенты по тирам',
    )
    await button('Библиотека').click()
    await button('Изменить NVIDIA').click()
    await expect(page.getByLabel('API-ключ', { exact: true })).toHaveValue('')
    await page.getByLabel('Название', { exact: true }).fill('Updated')
    await button('Сохранить').click()
    await expect(provider('Updated')).toBeVisible()
    await button('Удалить Updated').click()
    await button('Подтвердить удаление').click()
    await expect(provider('Updated')).toHaveCount(0)
    await expect(provider('Sybil')).toBeVisible()
    assert.equal(calls, 2)
    console.log(
      'PASS 2 × 30 models, grouped search, matrix, bounded diagnostics, 429 stop, mobile, edit and delete',
    )
  } finally {
    await browser?.close()
    if (child.exitCode === null) {
      child.kill()
      await once(child, 'exit')
    }
    server.close()
    fs.rmSync(dir, { recursive: true, force: true })
  }
}
run().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
