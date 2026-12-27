import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { demo, Problem, type S, type Task } from './types'

export type FileRef = S['TaskAttachment']
export type Feature = S['TaskFeature']
export type Doc = S['TaskDocument']
export type Details = S['TaskDetails']
export type Item = S['TaskItem']
export const policies = {
  together: 'Вся ветка одной выкладкой',
  sequential: 'По очереди после готовности всех',
  immediate: 'После каждого шага',
}
export const kinds: Record<string, string> = {
  feature: 'Разработка',
  fix: 'Исправление',
  refactor: 'Рефакторинг',
  docs: 'Документация',
  infra: 'Инфраструктура',
  research: 'Исследование',
  test: 'Тестирование',
  idea: 'Идея',
}
export const noteKinds: Record<string, string> = {
  note: 'Заметка',
  observation: 'Наблюдение',
  issue: 'Проблема',
  hypothesis: 'Гипотеза',
  reason: 'Причина',
  decision: 'Решение',
  failed: 'Неудачный подход',
  question: 'Вопрос',
  constraint: 'Ограничение',
  handoff: 'Передача работы',
  research: 'Исследование',
}
export function useCapabilities(project: string) {
  return useQuery({
    queryKey: ['task-capabilities', project],
    queryFn: async () => {
      const none: S['TaskCapabilities'] = { workspace: false, attachments: false }
      if (demo) return none
      try {
        return await api.capabilities(project)
      } catch (e) {
        if (e instanceof Problem && e.status === 404) return none
        throw e
      }
    },
    staleTime: 0,
    refetchInterval: 15000,
  })
}
export const number = (t: Task) => (t.workspace?.number ? '#' + t.workspace.number : t.taskId)
export const taskName = (t: Task) => number(t) + ' · ' + t.fields.title
export function members(f: Feature, items: Task[]) {
  const steps: (Task | undefined)[] = Array.from({ length: Math.min(f.size, 256) })
  for (const t of items) {
    const g = t.workspace?.details.feature
    if (g?.id === f.id && g.position >= 1 && g.position <= steps.length) steps[g.position - 1] = t
  }
  return steps
}
export function orders(t: Task) {
  const d = t.workspace?.details
  return Array.from(new Set([...(d?.orders ?? []), ...(d?.feature ? ['deploy'] : [])]))
}
// The first task takes the shared branch. Later participants cannot insert
// another task's commit between successive verified feature steps.
function firstStepWait(steps: (Task | undefined)[], items: Task[]) {
  const internal = new Set(steps.map((m) => m?.taskId))
  for (const [i, step] of steps.entries()) {
    if (!step) return 'Для старта фичи нужна задача для шага ' + (i + 1)
    if (step.status === 'cancelled') return 'Шаг ' + (i + 1) + ' отменён. Пересмотрите состав фичи'
    for (const id of step.fields.dependsOn) {
      if (internal.has(id)) continue
      const dep = items.find((m) => m.taskId === id)
      if (dep?.status !== 'done')
        return 'До старта фичи ждём завершения ' + (dep ? number(dep) : id) + ' для шага ' + (i + 1)
    }
  }
  return ''
}

function reviewPrefix(steps: (Task | undefined)[], position: number) {
  for (let i = 0; i < position - 1; i++) {
    const prev = steps[i]
    const input = prev?.workspace?.implementation
    const next = steps[i + 1]?.workspace?.implementation
    if (
      !prev ||
      !['verified', 'done'].includes(prev.status) ||
      !input ||
      !next ||
      input.commit !== next.base ||
      input.authority !== next.authority ||
      input.attemptId !== next.inputAttemptId ||
      input.generation !== next.inputGeneration ||
      input.revision !== next.inputRevision
    )
      return (
        'Пересмотрите реализацию шага ' +
        position +
        '. Результат шага ' +
        (i + 1) +
        ' отозван или изменился'
      )
  }
  return ''
}

export function waitingFor(t: Task, items: Task[]) {
  const w = t.workspace
  const f = w?.details.feature
  if (t.status === 'verified') {
    if (f && f.position > 1) {
      const steps = members(f, items)
      steps[f.position - 1] = t
      const review = reviewPrefix(steps, f.position)
      if (review) return review
    }
    if (w?.deployment) return 'Ждём подтверждения выкладки в ' + w.deployment.environment
    const pending = orders(t).filter((id) => !w?.receipts?.some((r) => r.id === id))
    if (pending.includes('deploy') && f && f.policy !== 'immediate') {
      const next = members(f, items).findIndex((m) => !m || !['verified', 'done'].includes(m.status))
      if (next >= 0) return 'До выкладки нужен результат шага ' + (next + 1)
    }
    return pending.length
      ? 'Ожидаем ' + pending.map((id) => (id === 'deploy' ? 'выкладку' : 'ордер ' + id)).join(', ')
      : 'Ждём подтверждения завершения'
  }
  if (!['blocked', 'pending', 'queued'].includes(t.status)) return ''
  if (w?.details.autonomous === false) return 'Автономное выполнение запрещено'
  for (const id of t.fields.dependsOn) {
    const dep = items.find((m) => m.taskId === id)
    if (dep?.status !== 'done') return 'Ждём завершения ' + (dep ? number(dep) : id)
  }
  if (f) {
    const steps = members(f, items)
    if (f.position === 1) {
      steps[0] = t
      const reason = firstStepWait(steps, items)
      if (reason) return reason
    }
    for (let i = 0; i < f.position - 1; i++) {
      const step = steps[i]
      if (!step) return 'Нужна задача для шага ' + (i + 1)
      if (['failed', 'cancelled'].includes(step.status)) return 'Нужен пересмотр шага ' + (i + 1)
      if (!['verified', 'done'].includes(step.status) || !step.workspace?.implementation)
        return 'Ждём проверки и коммита шага ' + (i + 1)
    }
  }
  return t.status === 'blocked' ? 'Условия запуска ещё не подтверждены' : ''
}

// A waiting feature shares the canonical blocked state with a failed prerequisite.
// Separate them in the task list without changing the execution contract.
export function stage(t: Task, items: Task[]) {
  if (t.status !== 'blocked' || !t.workspace?.details.feature) return t.status
  const f = t.workspace.details.feature
  if (
    t.workspace.details.autonomous === false ||
    t.fields.dependsOn.some((id) => items.find((m) => m.taskId === id)?.status !== 'done')
  )
    return t.status
  const prefix = members(f, items).slice(0, f.position - 1)
  if (prefix.some((m) => !m || ['failed', 'cancelled'].includes(m.status))) return t.status
  return prefix.some(
    (m) => m && (!m.workspace?.implementation || !['verified', 'done'].includes(m.status)),
  )
    ? 'awaiting'
    : t.status
}

// Preserve a newer journal when a slower read returns the same execution revision.
export function newest(last: Task | undefined, incoming: Task) {
  if (!last || last.taskId !== incoming.taskId || last.projectId !== incoming.projectId) return incoming
  const a = BigInt(last.revision),
    b = BigInt(incoming.revision)
  return a > b || (a === b && (last.workspace?.version ?? 0) > (incoming.workspace?.version ?? 0))
    ? last
    : incoming
}
export function safeURL(raw?: string) {
  if (!raw) return undefined
  try {
    const parsed = new URL(raw)
    if (['https:', 'http:'].includes(parsed.protocol) && !parsed.username && !parsed.password)
      return parsed.href
  } catch {
    /* Render untrusted links as text. */
  }
}
