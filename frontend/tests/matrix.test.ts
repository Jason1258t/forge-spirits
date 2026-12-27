import { expect, test } from 'vitest'
import {
  catalogLabel,
  availability,
  compareModels,
  modelEntries,
  routeView,
  type ModelEntry,
} from '../src/matrix'

const row: ModelEntry = {
  connectionId: 'local',
  model: 'model',
  harnesses: ['opencode'],
  enabled: true,
  status: 'listed',
  observedAt: '2026-03-01T04:05:06.123456789+03:00',
  detail: 'В каталоге',
}

test('model matrix · require complete entries and valid timestamps without inferring freshness', () => {
  const unknown: ModelEntry = { ...row, status: 'unknown', observedAt: null, harnesses: [] }
  expect(modelEntries({ items: [row, unknown] })).toEqual([row, unknown])
  expect(modelEntries({ items: [] })).toEqual([])
  for (const field of Object.keys(row)) {
    expect(() => modelEntries({ items: [row, { ...row, [field]: undefined }] })).toThrow()
  }
  for (const observedAt of ['2026-02-30T12:00:00Z', '2026-01-10', '2026-01-10T00:00:00', 'not a date']) {
    expect(() => modelEntries({ items: [{ ...row, observedAt }] })).toThrow()
  }
  for (const bad of [
    { status: 'healthy' },
    { enabled: 1 },
    { harnesses: [false] },
    { harnesses: ['codex', 'codex'] },
    { connectionId: '../wrong' },
    { model: 'bad model' },
    { detail: '' },
    { serving: 'unverified' },
  ]) {
    expect(() => modelEntries({ items: [{ ...row, ...bad } as ModelEntry] })).toThrow()
  }
})

const success = {
  harness: 'opencode',
  status: 'success' as const,
  observedAt: '2026-03-01T04:05:06Z',
  retryAfter: null,
}

test('model matrix · inference is optional, but every reported observation must be complete', () => {
  const page = [row, { ...row, inference: [] }, { ...row, inference: [success] }]
  expect(modelEntries({ items: page })).toEqual(page)
  for (const inference of [
    null,
    {},
    [null],
    ['success'],
    ...[
      { harness: ' ' },
      { status: 'listed' },
      { status: 'toString' },
      { stats: { calls: -1 } },
      { reason: 'http_429' },
      { reason: 'deadline_exceeded', status: 'error' },
      { reason: 'http_429', status: 'unknown' },
      { reason: 'provider-private', status: 'unknown' },
      { observedAt: null },
      { observedAt: '2026-02-29T04:05:06Z' },
      { retryAfter: 'tomorrow' },
      { retryAfter: undefined },
    ].map((bad) => [{ ...success, ...bad }]),
  ]) {
    expect(() => modelEntries({ items: [{ ...row, inference } as ModelEntry] })).toThrow(
      'Некорректный ответ',
    )
  }
})

test('model matrix · only the latest compatible outcome counts, regardless of catalog freshness', () => {
  const retryAfter = '2026-03-01T05:00:00Z'
  const end = Date.parse(retryAfter)
  const failed = { ...success, status: 'error' as const, observedAt: '2026-03-01T04:30:00Z', retryAfter }
  const mixed: ModelEntry = {
    ...row,
    status: 'stale',
    harnesses: ['opencode', 'codex'],
    inference: [failed, success, { ...success, harness: 'codex' }],
  }
  expect(routeView(mixed, '', end - 1)).toMatchObject({ successful: true, excluded: true })
  expect(routeView(mixed, 'opencode', end - 1)).toMatchObject({ successful: false, excluded: true })
  expect(routeView(mixed, 'opencode', end)).toMatchObject({ successful: false, excluded: false })
  expect(routeView(mixed, 'codex', end - 1)).toMatchObject({ successful: true, excluded: false })
  for (const candidate of [
    row,
    { ...mixed, enabled: false },
    { ...mixed, harnesses: ['deepseek'] },
    { ...row, inference: [{ ...success, retryAfter }] },
  ]) {
    expect(routeView(candidate, '', end - 1).successful).toBe(false)
  }
})

test('availability · newest evidence, admission and active CLI exclusion take precedence', () => {
  const now = Date.parse(success.observedAt)
  const view = (
    status: 'success' | 'unknown' | 'error',
    http: number,
    extra: Partial<ModelEntry> = {},
  ) =>
    routeView(
      { ...row, diagnostic: { status, http, observedAt: success.observedAt, latencyMs: 1 }, ...extra },
      'opencode',
      now,
    )
  const blocked = view('success', 200, {
    inference: [{ ...success, status: 'error', retryAfter: '2026-03-01T04:30:00Z' }],
  })
  const off = view('success', 200, { enabled: false })
  const ok = view('success', 200, { status: 'stale', tier: 'C' })
  const limited = view('error', 429)
  const unknown = view('unknown', 0)
  const fail = view('error', 404, { tier: 'S' })
  const fresh = routeView(row, 'opencode', now)
  const rows = [off, blocked, fail, limited, unknown, fresh, ok]
  expect(rows.toSorted((a, b) => compareModels(a, b, 'availability'))).toEqual([
    ok,
    fresh,
    unknown,
    limited,
    fail,
    blocked,
    off,
  ])
  expect(rows.toSorted((a, b) => compareModels(a, b, 'tier'))[0]).toBe(fail)
  expect(
    availability(
      view('error', 404, { inference: [{ ...success, observedAt: '2026-03-01T04:07:00Z' }] }),
    ),
  ).toBe(0)
  expect(
    availability(
      view('success', 200, {
        inference: [{ ...success, status: 'error', observedAt: '2026-03-01T04:07:00Z' }],
      }),
    ),
  ).not.toBe(0)
})

test('speed orders medians by unit, keeps unknowns last and never pools CLI samples', () => {
  const d = (median: number, lastAt = success.observedAt) => ({ median, lastAt, samples: 1, p95: null })
  const stats = (rate: number, ttft: number, lastAt?: string) => ({
    calls: 2,
    errors: 1,
    unknown: 0,
    ttftP95Ms: null,
    outputTokens: null,
    speed: { calls: 2, successes: 1, tokensPerSecond: d(rate, lastAt), ttftMs: d(ttft, lastAt) },
  })
  const a = {
    ...row,
    harnesses: ['opencode', 'deepseek'],
    inference: [
      { ...success, stats: stats(50, 1500) },
      { ...success, harness: 'deepseek', stats: stats(1, 5, '2026-03-02T00:00:00Z') },
    ],
  }
  const b = { ...row, connectionId: 'sybil', inference: [{ ...success, stats: stats(5, 150) }] }
  expect(modelEntries({ items: [a, b] })).toEqual([a, b])
  const sort = (cli: string, order: Parameters<typeof compareModels>[2]) =>
    [row, a, b]
      .map((r) => routeView(r, cli, 0))
      .sort((x, y) => compareModels(x, y, order))
      .map((v) => v.row)
  expect(sort('opencode', 'tokensPerSecond')).toEqual([a, b, row])
  expect(sort('opencode', 'ttftMs')).toEqual([b, a, row])
  expect(sort('', 'tokensPerSecond')).toEqual([b, a, row])
  expect(sort('', 'ttftMs')).toEqual([a, b, row])
  for (const invalid of [
    { median: NaN },
    { samples: 2 },
    { lastAt: 'yesterday' },
    { median: -2 },
    { p95: 100 },
  ]) {
    const bad = stats(1, 2)
    Object.assign(bad.speed.ttftMs, invalid)
    expect(() =>
      modelEntries({ items: [{ ...row, inference: [{ ...success, stats: bad }] }] }),
    ).toThrow()
  }
})

test('Sybil serving and provider refusals are separate observations', () => {
  expect(catalogLabel({ ...row, serving: 'live' })).toContain('live')
  expect(catalogLabel({ ...row, status: 'unavailable', serving: 'sleeping' })).toBe('Спит')
  expect(catalogLabel({ ...row, status: 'unavailable', serving: 'coming_soon' })).toBe('Скоро появится')
  expect(catalogLabel({ ...row, status: 'unknown', serving: 'unknown' })).toBe('Нет отметки live')
  expect(catalogLabel({ ...row, status: 'stale', serving: 'unknown' })).toBe('Данные устарели')
  const stale: ModelEntry = { ...row, status: 'stale', serving: 'unknown', inference: [success] }
  expect(availability(routeView(stale, 'opencode', Date.now()))).toBe(5)
  for (const reason of ['wake_limit', 'free_capacity_full'] as const) {
    const call = { ...success, status: 'error' as const, reason, retryAfter: '2026-03-02T01:05:06Z' }
    const [item] = modelEntries({ items: [{ ...row, inference: [call] }] })
    expect(availability(routeView(item, 'opencode', Date.parse(success.observedAt)))).toBe(6)
    expect(availability(routeView(item, 'opencode', Date.parse(call.retryAfter)))).toBe(3)
  }
})
