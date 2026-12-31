import { expect, it } from 'vitest'
import fixture from '../../contracts/fixtures/panel.json'
import { completedMessage } from '../src/sessionMessage'
import type { Attempt, Line, S } from '../src/types'

const a: Attempt = {
  ...fixture.Attempt,
  status: 'completed',
  attemptId: 'attempt-a',
  sessionIds: ['session-a'],
}
function line(
  eventId: string,
  position: string,
  kind: Line['kind'],
  phase: Line['phase'],
  text: string,
  revision = '1',
): Line {
  return { eventId, position, revision, kind, phase, text, at: '2026-12-31T12:00:00Z' }
}
function session(lines: Line[]): S['Session'] {
  return {
    attemptId: a.attemptId,
    sessionId: 'session-a',
    truncated: false,
    cursor: 'cursor',
    resumable: null,
    lines,
  }
}
it('returns only the latest completed public text, not tool output, status or partial text', () => {
  const lines = [
    line('m1', '1', 'message', 'complete', 'Начало'),
    line('m2', '2', 'message', 'streaming', 'часть'),
    line('m2', '2', 'message', 'complete', 'Файлы готовы', '2'),
    line('tool', '3', 'tool', 'complete', 'не сообщение'),
    line('pending', '4', 'message', 'streaming', 'только часть'),
    line('status', '5', 'status', 'complete', 'проверка пройдена'),
  ]
  expect(completedMessage(session(lines), a, 'session-a')?.text).toBe('Файлы готовы')
})
it('does not make up a summary when there is no completed message', () => {
  expect(
    completedMessage(session([line('failed', '1', 'error', 'failed', 'ошибка')]), a, 'session-a'),
  ).toBeUndefined()
  expect(
    completedMessage(session([line('partial', '1', 'message', 'streaming', 'часть')]), a, 'session-a'),
  ).toBeUndefined()
})
it('preserves a redacted message rather than resurrecting an earlier version', () => {
  const result = completedMessage(
    session([
      line('m', '1', 'message', 'streaming', 'часть'),
      line('m', '1', 'message', 'complete', '[redacted]', '2'),
    ]),
    a,
    'session-a',
  )
  expect(result?.text).toBe('[redacted]')
})
it('refuses another attempt, another session and an unbound session', () => {
  expect(() => completedMessage({ ...session([]), attemptId: 'other' }, a, 'session-a')).toThrow(
    'Сессия другой попытки',
  )
  expect(() => completedMessage({ ...session([]), sessionId: 'other' }, a, 'session-a')).toThrow(
    'Сессия другой попытки',
  )
  expect(() => completedMessage(session([]), { ...a, sessionIds: [] }, 'session-a')).toThrow(
    'Сессия другой попытки',
  )
})
