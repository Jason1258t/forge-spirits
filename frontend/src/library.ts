import type { components } from './schema'
type Schemas = components['schemas']
export const formats = {
  'openai-chat': 'OpenAI Chat',
  'openai-responses': 'OpenAI Responses',
  'anthropic-messages': 'Anthropic Messages',
}
export type Format = keyof typeof formats
export const harnessNames: Record<string, string> = {
  opencode: 'OpenCode',
  deepseek: 'DeepSeek',
  'claude-code': 'Claude Code',
  codex: 'Codex',
}
export const harnessName = (id: string) => (Object.hasOwn(harnessNames, id) ? harnessNames[id] : id)
export const compatibility: Record<Format, string[]> = {
  'openai-chat': ['opencode', 'deepseek'],
  'openai-responses': ['opencode', 'deepseek', 'codex'],
  'anthropic-messages': ['opencode', 'deepseek', 'claude-code'],
}
export type Settings = Schemas['ConnectionFields']
export type Connection = Schemas['Connection']
export function providerNames(items: Connection[]) {
  const pools = new Map<string, string>()
  for (const item of items) {
    if (item.gatewayId) pools.set(item.gatewayId, item.name)
  }
  return new Map([...pools].sort((a, b) => a[1].localeCompare(b[1])))
}
export type Probe = Schemas['ProbeResult']
export type Observation = Schemas['AnalyticsItem']
export const reference = /^env:[A-Za-z_][A-Za-z0-9_]*$/
export function validAddress(value: string, format: Format) {
  try {
    const u = new URL(value)
    const loopback =
      u.hostname === 'localhost' || u.hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(u.hostname)
    const v1 = /\/v1\/?$/.test(u.pathname)
    return (
      v1 === (format !== 'anthropic-messages') &&
      (u.protocol === 'https:' || (u.protocol === 'http:' && loopback)) &&
      !u.username &&
      !u.password &&
      !/[?#@\\\s]/.test(value) &&
      /^https?:\/\//i.test(value)
    )
  } catch {
    return false
  }
}
export function settings(c: Settings): Settings {
  return fields(c, 'gatewayId' in c && !!c.gatewayId)
}
function fields(c: Settings, managed: boolean): Settings {
  const { name, format, baseUrl, model, keyRef, enabled, revision } = c
  if (
    typeof keyRef !== 'string' ||
    !(reference.test(keyRef) || (managed && /^local:[a-f0-9]{32}$/.test(keyRef)))
  )
    throw new Error('Укажите ссылку env:NAME')
  if (!validAddress(baseUrl, format)) throw new Error('Укажите адрес API без пароля и параметров')
  if (
    !name.trim() ||
    !model.trim() ||
    !Object.hasOwn(formats, format) ||
    typeof enabled !== 'boolean' ||
    !Number.isSafeInteger(revision) ||
    revision < 0
  )
    throw new Error('Некорректная конфигурация')
  return { name: name.trim(), format, baseUrl, model: model.trim(), keyRef, enabled, revision }
}
export function connection(raw: Connection): Connection {
  if (
    typeof raw?.id !== 'string' ||
    !raw.id ||
    !Array.isArray(raw.harnesses) ||
    !raw.harnesses.every((h) => typeof h === 'string') ||
    !raw.revision
  )
    throw new Error('Некорректный ответ библиотеки')
  return {
    id: raw.id,
    ...fields(raw, !!raw.gatewayId),
    harnesses: raw.harnesses,
    ...(raw.gatewayId
      ? { gatewayId: raw.gatewayId, info: raw.info, tier: raw.tier, tierRevision: raw.tierRevision }
      : {}),
  }
}
export function observation(row: Observation): Observation {
  const count = (n: number) => Number.isSafeInteger(n) && n >= 0
  if (
    ![row.model, row.origin, row.harness].every((value) => typeof value === 'string') ||
    ![row.requests, row.calls, row.errors, row.passed, row.failed].every(count) ||
    [row.unknownCalls, row.reroutedCalls, row.unmatchedCalls, row.ttftSamples, row.tokenSamples].some(
      (n) => n !== undefined && (!count(n) || n > row.calls),
    ) ||
    row.errors + (row.unknownCalls ?? 0) > row.calls ||
    (row.reroutedCalls ?? 0) + (row.unmatchedCalls ?? 0) > row.calls ||
    (row.knownOutputTokens != null && !count(row.knownOutputTokens)) ||
    (row.outputTokens !== null && !count(row.outputTokens)) ||
    (row.ttftP95Ms !== null && (!Number.isFinite(row.ttftP95Ms) || row.ttftP95Ms < 0))
  )
    throw new Error('Некорректный ответ аналитики')
  return row
}
export function summarize(rows: Observation[]) {
  const sums = {
    requests: 0,
    calls: 0,
    errors: 0,
    passed: 0,
    failed: 0,
    outputTokens: 0 as number | null,
  }
  for (const row of rows) {
    for (const k of ['requests', 'calls', 'errors', 'passed', 'failed'] as const) sums[k] += row[k]
    sums.outputTokens = !row.calls
      ? sums.outputTokens
      : row.outputTokens == null || sums.outputTokens == null
        ? null
        : sums.outputTokens + row.outputTokens
  }
  if (!sums.calls) sums.outputTokens = null
  return sums
}

export function coverage(rows: Observation[]) {
  function sum(field: 'unknownCalls' | 'tokenSamples' | 'knownOutputTokens') {
    let n = 0
    for (const row of rows) {
      if (!row.calls) continue
      const value =
        field === 'tokenSamples' && row.outputTokens != null
          ? row.calls
          : field === 'knownOutputTokens'
            ? (row.outputTokens ?? row.knownOutputTokens ?? (row.tokenSamples === 0 ? 0 : null))
            : row[field]
      if (value == null) return null
      n += value
    }
    return n
  }
  const samples = sum('tokenSamples')
  return { unknown: sum('unknownCalls'), samples, known: samples ? sum('knownOutputTokens') : null }
}
