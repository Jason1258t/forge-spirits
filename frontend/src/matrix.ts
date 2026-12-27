import type { components } from './schema'
export const inferenceStates = {
  success: ['Успешно', 'green'],
  error: ['Ошибка', 'red'],
  unknown: ['Исход неизвестен', 'orange'],
} as const

type Inference = components['schemas']['InferenceObservation']
export type ModelEntry = components['schemas']['ModelMatrixItem']

export const inferenceReasons = {
  wake_limit: 'HTTP 429 · Исчерпан лимит пробуждений модели.',
  free_capacity_full: 'HTTP 429 · Все бесплатные мощности заняты.',
  http_429: 'HTTP 429 · Запрос отклонён. Остаток квоты неизвестен.',
  deadline_exceeded: 'Истекло время ожидания вызова на шлюзе.',
  canceled: 'Ожидание вызова отменено.',
} satisfies Record<NonNullable<Inference['reason']>, string>

function isLimit(reason: Inference['reason']) {
  return reason === 'http_429' || reason === 'wake_limit' || reason === 'free_capacity_full'
}

export function catalogLabel(row: ModelEntry) {
  if (row.status === 'listed' && row.serving === 'live') return 'В сети (live)'
  if (row.status === 'unavailable' && row.serving === 'sleeping') return 'Спит'
  if (row.status === 'unavailable' && row.serving === 'coming_soon') return 'Скоро появится'
  if ((row.status === 'unknown' || row.status === 'listed') && row.serving === 'unknown')
    return 'Нет отметки live'
  return catalogStates[row.status][0]
}

export const catalogStates = {
  listed: ['В каталоге', 'green'],
  unavailable: ['Недоступно', 'red'],
  unknown: ['Нет данных', 'muted'],
  stale: ['Данные устарели', 'orange'],
  disabled: ['Выключено', 'muted'],
} as const

function timestamp(value: string | null) {
  if (value === null) return true
  if (
    typeof value !== 'string' ||
    !/^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d+)?(Z|[+-]\d\d:\d\d)$/i.test(value) ||
    !Number.isFinite(Date.parse(value))
  )
    return false
  // Date.parse normalizes impossible dates such as February 30.
  const day = value.slice(0, 10)
  return new Date(day).toISOString().startsWith(day)
}

const text = (value: string) => typeof value === 'string' && !!value.trim()
export const metrics = {
  tokensPerSecond: ['Генерация ≈', 'ток/с', -1],
  charsPerSecond: ['Текст', 'симв/с', -1],
  ttftMs: ['Первый текст', 'мс', 1],
  durationMs: ['Весь ответ', 'мс', 1],
  maxGapMs: ['Макс. пауза', 'мс', 1],
} as const
export type Metric = keyof typeof metrics
export const metricKeys = Object.keys(metrics) as Metric[]
const count = (n: number) => Number.isSafeInteger(n) && n >= 0
const measure = (n: number) => Number.isFinite(n) && n >= 0
function validSpeed(speed: components['schemas']['SpeedStats'] | undefined, calls: number) {
  if (speed === undefined) return true
  return (
    speed &&
    count(speed.calls) &&
    speed.calls > 0 &&
    speed.calls <= calls &&
    count(speed.successes) &&
    speed.successes <= speed.calls &&
    metricKeys.every((key) => {
      const d = speed[key]
      return (
        d === undefined ||
        (d &&
          count(d.samples) &&
          d.samples > 0 &&
          d.samples <= speed.successes &&
          measure(d.median) &&
          (d.samples < 20 ? d.p95 === null : d.p95 !== null && measure(d.p95) && d.p95 >= d.median) &&
          d.lastAt !== null &&
          timestamp(d.lastAt))
      )
    })
  )
}
function validStats(stats: Inference['stats']) {
  if (stats === undefined) return true
  return (
    stats &&
    [stats.calls, stats.unknown, stats.errors].every(count) &&
    stats.calls > 0 &&
    stats.calls <= 100 &&
    stats.unknown + stats.errors <= stats.calls &&
    validSpeed(stats.speed, stats.calls) &&
    (stats.outputTokens === null || count(stats.outputTokens)) &&
    (stats.ttftP95Ms === null || count(stats.ttftP95Ms))
  )
}
function validInference(calls: Inference[] | undefined) {
  return (
    calls === undefined ||
    (Array.isArray(calls) &&
      calls.every(
        (call) =>
          call &&
          text(call.harness) &&
          typeof call.status === 'string' &&
          Object.hasOwn(inferenceStates, call.status) &&
          (call.reason === undefined ||
            (typeof call.reason === 'string' &&
              Object.hasOwn(inferenceReasons, call.reason) &&
              call.status === (isLimit(call.reason) ? 'error' : 'unknown'))) &&
          validStats(call.stats) &&
          call.observedAt !== null &&
          timestamp(call.observedAt) &&
          timestamp(call.retryAfter),
      ))
  )
}

export function modelEntries(page: { items: ModelEntry[] }) {
  if (
    !Array.isArray(page?.items) ||
    !page.items.every(
      (item) =>
        item &&
        text(item.connectionId) &&
        /^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$/.test(item.connectionId) &&
        text(item.model) &&
        /^[a-zA-Z0-9][a-zA-Z0-9_./:+@~-]{0,199}$/.test(item.model) &&
        Array.isArray(item.harnesses) &&
        item.harnesses.every(text) &&
        new Set(item.harnesses).size === item.harnesses.length &&
        typeof item.enabled === 'boolean' &&
        typeof item.status === 'string' &&
        Object.hasOwn(catalogStates, item.status) &&
        (item.serving === undefined ||
          ['live', 'sleeping', 'coming_soon', 'unknown'].includes(item.serving)) &&
        text(item.detail) &&
        Array.from(item.detail).length <= 256 &&
        timestamp(item.observedAt) &&
        (!item.diagnostic ||
          (Object.hasOwn(inferenceStates, item.diagnostic.status) &&
            Number.isSafeInteger(item.diagnostic.http) &&
            Number.isSafeInteger(item.diagnostic.latencyMs) &&
            item.diagnostic.observedAt !== null &&
            timestamp(item.diagnostic.observedAt))) &&
        validInference(item.inference),
    )
  )
    throw new Error('Некорректный ответ матрицы моделей. Проверьте формат данных на Backend.')
  return page.items
}

// This is presentation order only. Catalog results never establish inference success.
export function routeView(row: ModelEntry, cli: string, now: number) {
  const latest = new Map<string, Inference>()
  for (const call of row.inference ?? []) {
    if (cli && call.harness !== cli) continue
    const previous = latest.get(call.harness)
    if (!previous || Date.parse(call.observedAt) > Date.parse(previous.observedAt))
      latest.set(call.harness, call)
  }
  const calls = Array.from(latest.values(), (call) => ({
    ...call,
    excluded: call.retryAfter !== null && Date.parse(call.retryAfter) > now,
  }))
  const compatible = row.harnesses.filter((h) => !cli || h === cli)
  const enabled = row.enabled && row.status !== 'disabled' && compatible.length > 0
  const successes = calls.filter(
    (call) => compatible.includes(call.harness) && !call.excluded && call.status === 'success',
  )
  const excluded = calls.some((call) => call.excluded)
  const blocked = compatible.every((h) => calls.some((call) => call.harness === h && call.excluded))
  const successful = enabled && successes.length > 0
  return {
    row,
    calls,
    successful,
    excluded,
    priority: !enabled ? 3 : blocked ? 2 : successful ? 0 : 1,
    lastSuccess: successful ? Math.max(...successes.map((call) => Date.parse(call.observedAt))) : 0,
  }
}

export const tierNames = {
  S: 'Архитектура и сложные изменения',
  A: 'Разработка и исправления с тестами',
  B: 'Небольшие правки',
  C: 'Вспомогательные операции',
  specialist: 'Специалисты вне разработки',
} satisfies Record<components['schemas']['ModelTier'], string>
export const tierLabel = (t?: ModelEntry['tier']) =>
  !t ? 'Без тира' : t === 'specialist' ? 'Специалист' : 'Тир ' + t
export const sortModes = {
  tier: 'По тирам',
  availability: 'Сначала доступные',
  name: 'По имени',
  calls: 'По вызовам CLI',
  tokensPerSecond: 'Больше ток/с',
  charsPerSecond: 'Больше симв/с',
  ttftMs: 'Быстрее первый текст',
  durationMs: 'Быстрее весь ответ',
  maxGapMs: 'Короче паузы',
}
export type ModelOrder = keyof typeof sortModes

type View = ReturnType<typeof routeView>
export function availability(view: View) {
  const { row, calls, priority } = view
  if (priority === 3) return 7
  if (priority === 2) return 6
  if (
    row.status === 'unavailable' ||
    (row.serving !== undefined && (row.status !== 'listed' || row.serving !== 'live'))
  )
    return 5
  const recent = row.diagnostic
  let status = recent?.status
  let limited = recent?.http === 429
  let at = recent ? Date.parse(recent.observedAt) : 0
  for (const c of calls) {
    if (c.excluded || !row.harnesses.includes(c.harness) || Date.parse(c.observedAt) < at) continue
    at = Date.parse(c.observedAt)
    status = c.status
    limited = isLimit(c.reason)
  }
  if (status === 'success') return 0
  if (!status) return 1
  if (status === 'unknown') return 2
  return limited ? 3 : 4
}
const levels = [...Object.keys(tierNames), '']
export function isMetric(order: ModelOrder): order is Metric {
  return Object.hasOwn(metrics, order)
}

// With no CLI filter use the most recently measured CLI for this metric.
// Never pool medians across CLIs or replace missing token counts with characters.
export function latestMetric(view: View, key: Metric) {
  let latest: components['schemas']['SpeedDistribution'] | undefined
  for (const call of view.calls) {
    const d = call.stats?.speed?.[key]
    if (
      d &&
      view.row.harnesses.includes(call.harness) &&
      (!latest || Date.parse(d.lastAt) > Date.parse(latest.lastAt))
    )
      latest = d
  }
  return latest
}

export function compareModels(a: View, b: View, order: ModelOrder) {
  const alpha = () => a.row.model.localeCompare(b.row.model)
  if (order === 'name') return alpha()
  if (isMetric(order)) {
    const x = latestMetric(a, order),
      y = latestMetric(b, order)
    if (!x || !y) return Number(!x) - Number(!y) || alpha()
    return (x.median - y.median) * metrics[order][2] || alpha()
  }
  const working = () => a.priority - b.priority || b.lastSuccess - a.lastSuccess
  if (order === 'calls') return working() || alpha()
  const tier = order === 'tier' ? levels.indexOf(a.row.tier ?? '') - levels.indexOf(b.row.tier ?? '') : 0
  return tier || availability(a) - availability(b) || working() || alpha()
}
