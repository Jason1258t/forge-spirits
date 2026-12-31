import type { Attempt, Line, S } from './types'
import { normalize } from './stream'

// Only the public, completed message rows already returned by Session API.
// Do not treat tool output, progress, streaming chunks or verification as prose.
export function completedMessage(session: S['Session'], a: Attempt, id: string): Line | undefined {
  if (session.attemptId !== a.attemptId || session.sessionId !== id || !a.sessionIds.includes(id))
    throw new Error('Сессия другой попытки')
  return normalize(session).lines.findLast(
    (l) => l.kind === 'message' && l.phase === 'complete' && l.text.trim() !== '',
  )
}
