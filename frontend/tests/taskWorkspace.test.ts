import { describe, it, expect } from 'vitest'
import type { Task } from '../src/types'
import { members, newest, safeURL, waitingFor } from '../src/taskWorkspace'

const feature = {
  title: 'Ковка',
  id: 'anvil',
  policy: 'together' as const,
  size: 3,
  position: 1,
  branch: 'work',
}
const task = (id: string, position: number, status: Task['status'] = 'pending') =>
  ({
    projectId: 'site',
    taskId: id,
    status,
    revision: '2',
    fields: { title: id, dependsOn: [] },
    workspace: {
      version: 1,
      details: { feature: { ...feature, position } },
      implementation: status === 'verified' ? { commit: 'tree' } : null,
    },
  }) as unknown as Task
describe('Рабочее пространство задачи', () => {
  it('показывает свободные шаги и не превращает ожидание в отказ', () => {
    const a = task('A', 1, 'review'),
      c = task('C', 3)
    expect(members(feature, [c, a])).toEqual([a, undefined, c])
    expect(waitingFor(c, [a, c])).toContain('Ждём проверки')
    const verified = task('A', 1, 'verified')
    expect(waitingFor(c, [verified, c])).toContain('Нужна задача для шага 2')
    const b = task('B', 2)
    expect(waitingFor(b, [verified, b, c])).toBe('')
    b.fields.dependsOn = ['A']
    expect(waitingFor(b, [verified, b, c])).toContain('Ждём завершения A')
    expect(waitingFor(verified, [verified, b, c])).toContain('До выкладки нужен результат шага 2')
  })
  it('ждёт карточек всех шагов, отмечает отмену и внешние условия поздних шагов', () => {
    const a = task('A', 1, 'queued'),
      b = task('B', 2),
      c = task('C', 3),
      x = task('X', 1, 'verified')
    x.workspace!.details.feature = null
    expect(waitingFor(a, [a, c])).toContain('нужна задача для шага 2')
    c.status = 'cancelled'
    expect(waitingFor(a, [a, b, c])).toContain('Шаг 3 отменён')
    c.status = 'pending'
    b.fields.dependsOn = ['X']
    expect(waitingFor(a, [a, b, c, x])).toContain('завершения X для шага 2')
    x.status = 'done'
    expect(waitingFor(a, [a, b, c, x])).toBe('')
    b.fields.dependsOn = ['A']
    expect(waitingFor(a, [a, b, c, x])).toBe('')
    expect(waitingFor(b, [a, b, c, x])).toContain('Ждём завершения A')
  })
  it('требует пересмотра после отзыва или замены попытки в начале цепочки даже с тем же SHA', () => {
    const a = task('A', 1, 'verified'),
      b = task('B', 2, 'verified'),
      c = task('C', 3, 'verified')
    const steps = [a, b, c]
    for (const [i, t] of steps.entries())
      Object.assign(t.workspace!.implementation!, {
        attemptId: 'attempt' + i,
        commit: 'commit' + i,
        generation: 1,
        revision: 1,
        authority: 'local',
        base: 'commit' + (i - 1),
        inputAttemptId: 'attempt' + (i - 1),
        inputGeneration: 1,
        inputRevision: 1,
      })
    expect(waitingFor(c, steps)).toContain('Ожидаем выкладку')
    a.status = 'failed'
    expect(waitingFor(b, steps)).toContain('Пересмотрите реализацию шага 2')
    expect(waitingFor(c, steps)).toContain('Пересмотрите реализацию шага 3')
    a.status = 'verified'
    a.workspace!.implementation!.attemptId = 'rebuilt'
    expect(waitingFor(c, steps)).toContain('Пересмотрите реализацию шага 3')
    b.workspace!.implementation!.inputAttemptId = 'rebuilt'
    expect(waitingFor(c, steps)).toContain('Ожидаем выкладку')
  })
  it('сохраняет журнал при позднем ответе и равной ревизии выполнения', () => {
    const next = task('A', 1),
      old = task('A', 1)
    next.workspace!.version = 3
    expect(newest(next, old)).toBe(next)
    expect(newest(old, next)).toBe(next)
  })
  it('запрещает исполняемые, относительные и авторизованные ссылки', () => {
    for (const url of [
      'javascript:alert(1)',
      'data:text/html,test',
      '/api/v1',
      'https://user:pass@example.org',
    ])
      expect(safeURL(url)).toBeUndefined()
    expect(safeURL('https://example.org')).toBe('https://example.org/')
  })
})
