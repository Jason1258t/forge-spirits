import { createElement, type ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { expect, it, vi } from 'vitest'
import fixture from '../../contracts/fixtures/panel.json'
import { Report } from '../src/Report'
import type { Attempt, Line, Task } from '../src/types'

vi.mock('../src/TaskText', () => ({
  TaskText: ({ text }: { text: string }) => createElement('div', null, text),
}))
const attempt: Attempt = { ...fixture.Attempt, status: 'failed', reportId: 'r1' }
const task: Task = { ...fixture.Task, status: 'failed' }
const report = { ...fixture.Report, verification: 'failed', summary: 'contractor_failed' }
const message: Line = {
  eventId: 'm',
  position: '1',
  revision: '1',
  at: '2026-12-31T12:00:00Z',
  kind: 'message',
  phase: 'complete',
  text: 'Частичная проверка: артефакт не сохранён.',
}
function view(data: { message?: Line; truncated: boolean; gap: boolean }): string {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(['report', attempt.workerId, attempt.reportId, attempt.attemptId], report)
  client.setQueryData(
    [
      'report-session',
      attempt.workerId,
      attempt.projectId,
      attempt.attemptId,
      attempt.generation,
      attempt.reportId,
      's1',
    ],
    data,
  )
  const tree = createElement(QueryClientProvider, {
    client,
    children: createElement(Report, { a: attempt, task }) as ReactNode,
  })
  const markup = renderToStaticMarkup(tree)
  client.clear()
  return markup
}
it('renders the public message separately from the technical failed report', () => {
  const html = view({ message, truncated: false, gap: false })
  expect(html).toContain(message.text)
  expect(html).toContain('contractor_failed')
  expect(html).toContain('Текст исполнителя, не подтверждение проверки или доставки.')
  expect(html).toContain('Последнее'.toLowerCase())
})
it('explicitly reports missing or incomplete transcript without fabricating a message', () => {
  const html = view({ truncated: true, gap: true })
  expect(html).toContain('Завершённое текстовое сообщение не сохранено.')
  expect(html).toContain('История неполная')
  expect(html).not.toContain(message.text)
})
