import { harnessName, harnessNames, type Connection } from './library'
import type { components } from './schema'
export type RouteFields = components['schemas']['RouteFields']
export type Route = components['schemas']['Route']

export const routeId = /^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$/
export const limits = { connections: 16, calls: 10000, seconds: 86400 }
export const validLimit = (n: number, max: number) => Number.isInteger(n) && n >= 1 && n <= max

// The library advertises compatibility for each saved connection. Enabled is
// independent: the gateway checks eligibility again when resolving a launch.
export function chainError(fields: RouteFields, library: Connection[]) {
  const { connections, harness, fallbackOnLimit } = fields
  if (fields.gateways) {
    if (!fields.gateways.length || fields.gateways.length > limits.connections)
      return 'Выберите от 1 до 16 шлюзов.'
    for (const id of fields.gateways) {
      const models = library.filter((c) => c.gatewayId === id)
      if (!models.length) return 'Шлюз ' + id + ' отсутствует или пуст.'
      if (fields.delegate && (harness !== 'opencode' || models.some((c) => c.format !== 'openai-chat')))
        return 'Для делегирования нужны OpenCode и шлюзы OpenAI Chat.'
      if (!models.some((c) => c.harnesses.includes(harness)))
        return models[0].name + ' не поддерживает ' + harnessName(harness) + '.'
    }
    return
  }
  const targets = connections.map((id) => library.find((c) => c.id === id))
  for (const [i, target] of targets.entries()) {
    if (!target) return 'Нет подключения ' + connections[i] + '. Уберите его из цепочки.'
    if (target.gatewayId !== targets[0]?.gatewayId)
      return 'Выберите модели одного шлюза для всей цепочки.'
    if (
      fields.delegate &&
      (!target.gatewayId ||
        harness !== 'opencode' ||
        target.format !== 'openai-chat' ||
        !['S', 'A'].includes(target.tier ?? ''))
    )
      return 'Для делегирования нужны OpenCode и ведущие модели тира S или A одного шлюза OpenAI Chat.'
    if (!target.harnesses.includes(harness))
      return target.name + ' не поддерживает ' + harnessName(harness) + '.'
  }
  if (fallbackOnLimit && (targets.length < 2 || targets.some((c) => c?.format !== targets[0]?.format)))
    return 'Для резерва нужны хотя бы два подключения одного формата.'
}

export function routeFields(value: RouteFields): RouteFields {
  const { harness, connections, fallbackOnLimit, maxCalls, timeoutSeconds, gateways, minTier } = value
  if (
    typeof harness !== 'string' ||
    !Object.hasOwn(harnessNames, harness) ||
    !Array.isArray(connections) ||
    (minTier !== undefined && !['S', 'A', 'B', 'C'].includes(minTier)) ||
    (gateways === undefined
      ? !validLimit(connections.length, limits.connections)
      : !Array.isArray(gateways) ||
        !validLimit(gateways.length, limits.connections) ||
        !gateways.every((id) => typeof id === 'string' && routeId.test(id)) ||
        new Set(gateways).size !== gateways.length ||
        !!connections.length ||
        !minTier ||
        fallbackOnLimit) ||
    (value.delegate && harness !== 'opencode') ||
    !connections.every((id) => typeof id === 'string' && routeId.test(id)) ||
    new Set(connections).size !== connections.length ||
    (value.delegate !== undefined && typeof value.delegate !== 'boolean') ||
    typeof fallbackOnLimit !== 'boolean' ||
    (fallbackOnLimit && connections.length < 2) ||
    !validLimit(maxCalls, limits.calls) ||
    !validLimit(timeoutSeconds, limits.seconds)
  )
    throw new Error('Проверьте исполнителя, цепочку подключений и лимиты маршрута.')
  return {
    harness,
    connections,
    fallbackOnLimit,
    maxCalls,
    timeoutSeconds,
    ...(gateways ? { gateways } : {}),
    ...(minTier ? { minTier } : {}),
    ...(value.delegate ? { delegate: true } : {}),
  }
}

export function route(value: Route): Route {
  if (
    typeof value?.id !== 'string' ||
    !routeId.test(value.id) ||
    !Number.isSafeInteger(value.revision) ||
    value.revision < 1
  )
    throw new Error('Некорректный ответ библиотеки маршрутов')
  return { id: value.id, revision: value.revision, ...routeFields(value) }
}

export function routePage(page: components['schemas']['RoutePage']) {
  if (!Array.isArray(page?.items) || new Set(page.items.map((v) => v?.id)).size !== page.items.length)
    throw new Error('Некорректный список маршрутов')
  return page.items.map(route)
}
