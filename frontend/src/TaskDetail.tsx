import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import {
  ChevronDown,
  GitBranch,
  ListChecks,
  BookOpen,
  ClipboardCheck,
  ScrollText,
  Clock,
  Plus,
} from 'lucide-react'
import { api } from './api'
import { ErrorBox, phases, states } from './ui'
import { AttachmentUnavailable, FileRow, Upload } from './TaskFiles'
import { TaskText } from './TaskText'
import { useRefresh } from './TaskEditor'
import {
  members,
  policies,
  orders,
  kinds,
  noteKinds,
  stage,
  taskName,
  waitingFor,
  safeURL,
  useCapabilities,
  type FileRef,
} from './taskWorkspace'
import type { Task, S, Attempt } from './types'
import c from './task.module.css'
import s from './style.module.css'

const when = (date: string) =>
  new Date(date).toLocaleString('ru-RU', { dateStyle: 'short', timeStyle: 'short' })
type Props = { t: Task; items: Task[]; open: (id: string) => void }

function FeatureLine({ t, items, open }: Props) {
  const f = t.workspace?.details.feature
  if (!f) return null
  const steps = members(f, [...items.filter((m) => m.taskId !== t.taskId), t])
  return (
    <section className={c.line} aria-label="Ветка фичи">
      <div className={c.row}>
        <GitBranch data-color="iris" />
        <b>{f.title}</b>
        <code>{f.branch}</code>
      </div>
      <ol>
        {steps.map((m, i) => {
          const [status, Icon, color] = states[m ? stage(m, items) : 'pending']
          return (
            <li key={i} data-color={m ? color : 'muted'}>
              <button
                disabled={!m}
                aria-current={m?.taskId === t.taskId ? 'step' : undefined}
                onClick={() => m && open(m.taskId)}
              >
                <Icon />
                <strong>
                  {i + 1}. {m?.fields.title ?? 'Нет задачи'}
                </strong>
                <span>{m ? status : 'Шаг свободен'}</span>
                {m?.workspace?.implementation && (
                  <code>{m.workspace.implementation.commit.slice(0, 9)}</code>
                )}
              </button>
            </li>
          )
        })}
      </ol>
      <small>
        Шаг {f.position} из {f.size} · {policies[f.policy]}
      </small>
    </section>
  )
}

function Edition({ versions }: { versions: S['TaskEdition'][] }) {
  const [selected, select] = useState(0)
  const [split, compare] = useState(false)
  const doc = versions.find((v) => v.version === selected) ?? versions.at(-1)!
  const prev = versions[versions.indexOf(doc) - 1]
  function render(entry: S['TaskEdition']) {
    return (
      <div className={c.stack}>
        <small>
          Редакция {entry.version} · {entry.actor} · {when(entry.at)}
        </small>
        <strong>{entry.title}</strong>
        <TaskText text={entry.body} />
        {!!entry.stages?.length && (
          <ol>
            {entry.stages.map((line, i) => (
              <li key={i}>{line}</li>
            ))}
          </ol>
        )}
      </div>
    )
  }
  return (
    <div className={c.stack}>
      <div className={c.row}>
        <select
          aria-label="Редакция"
          value={doc.version}
          onChange={(e) => select(Number(e.target.value))}
        >
          {versions.map((v) => (
            <option key={v.version} value={v.version}>
              {v.version} · {when(v.at)}
            </option>
          ))}
        </select>
        {prev && (
          <button aria-pressed={split} onClick={() => compare(!split)}>
            {split ? 'Скрыть сравнение' : 'Сравнить с предыдущей'}
          </button>
        )}
      </div>
      <div className={split && prev ? c.pair : ''}>
        {split && prev && render(prev)}
        {render(doc)}
      </div>
    </div>
  )
}

function Records({ t, attachments }: { t: Task; attachments: boolean }) {
  const w = t.workspace
  const [q, search] = useState('')
  const [filter, choose] = useState('')
  const [kind, pick] = useState('')
  const [after, cursor] = useState(0)
  const [note, set] = useState<S['TaskNote']>({ kind: 'note', text: '' })
  const [file, attach] = useState<FileRef>()
  const [uploading, busy] = useState(false)
  const refresh = useRefresh(t.projectId)
  const update = useMutation({
    mutationFn: (change: Omit<S['TaskEdit'], 'version'>) => api.amend(t, change),
    onSuccess: (task, change) => {
      refresh(task)
      if (change.note) {
        set({ kind: 'note', text: '' })
        attach(undefined)
      }
    },
  })
  const names: Record<string, string> = {
    ...noteKinds,
    confirmed: 'Подтверждение',
    intent: 'Намерение',
    attempt: 'Попытка',
    edit: 'Изменение',
  }
  const journal = w?.journal ?? []
  const matched = journal.filter(
    (n) =>
      n.sequence > after &&
      (!kind || n.kind === kind) &&
      (!filter || n.orderId === filter) &&
      [n.actor, n.text, n.evidence, n.attemptId, n.orderId]
        .join(' ')
        .toLowerCase()
        .includes(q.toLowerCase()),
  )
  const ids = orders(t)
  const archive = w?.archived || t.status === 'done' || t.status === 'cancelled'
  function linked(id: string) {
    search('')
    pick('')
    choose(id)
    cursor(0)
  }
  return (
    <section className={c.stack} aria-label="Ордера и журнал">
      <h3 className={c.row}>
        <ClipboardCheck />
        Ордера и доставка
      </h3>
      {!ids.length && <small>Обязательные ордера не указаны.</small>}
      {ids.map((id) => {
        const receipt = w?.receipts?.find((r) => r.id === id)
        const op = receipt ?? (id === 'deploy' ? w?.deployment : undefined)
        return (
          <div className={c.record} key={id} id={'order-' + id}>
            <div className={c.row}>
              <strong>{id === 'deploy' ? 'Выкладка' : id}</strong>
              <small data-color={receipt ? 'green' : 'orange'}>
                {receipt ? 'Подтверждено' : op ? 'Требуется сверка' : 'Ожидает исполнения'}
              </small>
              <button
                onClick={() => {
                  linked(id)
                  document.getElementById('journal')?.scrollIntoView()
                }}
              >
                Записи журнала
              </button>
            </div>
            {op && (
              <>
                <code>
                  {op.operationId} · {op.environment}
                </code>
                <small>Коммит {op.commit}</small>
                {op.tip && (
                  <small>
                    Вершина {op.tip} · SHA-256 {op.artifactSHA256}
                  </small>
                )}
                {op.evidence}
              </>
            )}
          </div>
        )
      })}
      {w?.implementation && (
        <details className={c.fold}>
          <summary>
            Пакет · {w.implementation.commit.slice(0, 10)} <ChevronDown />
          </summary>
          <small>База {w.implementation.base}</small>
          <small>Коммит {w.implementation.commit}</small>
          <small>Дерево {w.implementation.tree}</small>
          <small>SHA-256 {w.implementation.sha256}</small>
          {w.implementation.inputAttemptId && (
            <small>
              Основание · {w.implementation.inputAttemptId} · Поколение{' '}
              {w.implementation.inputGeneration} · Ревизия {w.implementation.inputRevision}
            </small>
          )}
          <small>
            Попытка {w.implementation.attemptId} · Отчёт {w.implementation.reportId}
          </small>
          {w.implementation.planId && (
            <small>
              План {w.implementation.planId} · Редакция {w.implementation.planVersion}
            </small>
          )}
          {w.implementation.verification}
        </details>
      )}
      <h3 className={c.row} id="journal">
        <ScrollText />
        Журнал {archive ? '· архив' : ''}{' '}
        <small>
          {matched.length} из {journal.length}
        </small>
      </h3>
      <div className={c.row}>
        <input
          type="search"
          aria-label="Поиск в журнале"
          placeholder="Текст, автор или попытка"
          value={q}
          onChange={(e) => search(e.target.value)}
        />
        <select aria-label="Тип записи" value={kind} onChange={(e) => pick(e.target.value)}>
          <option value="">Все записи</option>
          {Array.from(new Set(journal.map((n) => n.kind)), (k) => (
            <option value={k} key={k}>
              {names[k] ?? k}
            </option>
          ))}
        </select>
        <input
          type="number"
          min={0}
          aria-label="После записи"
          placeholder="После №"
          value={after || ''}
          onChange={(e) => cursor(Number(e.target.value))}
        />
      </div>
      {filter && (
        <button className={s.outline} onClick={() => choose('')}>
          Ордер {filter} · Сбросить фильтр
        </button>
      )}
      {!archive && (
        <details className={c.fold}>
          <summary>
            <Plus />
            Добавить запись
          </summary>
          <form
            className={s.form}
            onSubmit={(e) => {
              e.preventDefault()
              if (!uploading && !update.isPending && note.text.trim())
                update.mutate({
                  note: file ? { ...note, attachmentId: file.id } : note,
                  attachment: file,
                })
            }}
          >
            <fieldset disabled={update.isPending}>
              <div className={c.pair}>
                <label>
                  Событие
                  <select value={note.kind} onChange={(e) => set({ ...note, kind: e.target.value })}>
                    {Object.entries(noteKinds).map(([v, name]) => (
                      <option key={v} value={v}>
                        {name}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  Ордер
                  <select
                    value={note.orderId ?? ''}
                    onChange={(e) => set({ ...note, orderId: e.target.value })}
                  >
                    <option value="">Без ордера</option>
                    {ids.map((id) => (
                      <option key={id}>{id}</option>
                    ))}
                  </select>
                </label>
              </div>
              <label>
                Текст записи
                <textarea
                  rows={4}
                  maxLength={16384}
                  required
                  value={note.text}
                  onChange={(e) => set({ ...note, text: e.target.value })}
                />
              </label>
              <label>
                Доказательство
                <input
                  maxLength={1024}
                  value={note.evidence ?? ''}
                  onChange={(e) => set({ ...note, evidence: e.target.value })}
                />
              </label>
              <div className={c.pair}>
                <label>
                  Попытка
                  <input
                    value={note.attemptId ?? ''}
                    onChange={(e) => set({ ...note, attemptId: e.target.value })}
                  />
                </label>
                <label>
                  Документ
                  <select
                    value={note.documentId ?? ''}
                    onChange={(e) => set({ ...note, documentId: e.target.value })}
                  >
                    <option value="">Без документа</option>
                    {w?.details.documents?.map((doc) => (
                      <option value={doc.id} key={doc.id}>
                        {doc.title}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
              {file ? (
                <FileRow file={file} remove={() => attach(undefined)} />
              ) : (
                <>
                  {attachments && !!w?.attachments?.length && (
                    <label>
                      Материал
                      <select
                        value={note.attachmentId ?? ''}
                        onChange={(e) => set({ ...note, attachmentId: e.target.value })}
                      >
                        <option value="">Без файла</option>
                        {w.attachments.map((a) => (
                          <option value={a.id} key={a.id}>
                            {a.name}
                          </option>
                        ))}
                      </select>
                    </label>
                  )}
                  {attachments && !note.attachmentId && (
                    <Upload project={t.projectId} add={attach} busy={busy} diagnostic />
                  )}
                </>
              )}
              <button
                className={s.primary}
                disabled={
                  uploading || !note.text.trim() || (!attachments && !!(file || note.attachmentId))
                }
              >
                Записать в журнал
              </button>
            </fieldset>
          </form>
        </details>
      )}
      {update.error && <ErrorBox error={update.error} />}
      {!matched.length && <small>Нет записей по заданным условиям.</small>}
      {matched
        .slice()
        .reverse()
        .map((n) => {
          const ref = w?.attachments?.find((a) => a.id === n.attachmentId)
          return (
            <div className={c.record} key={n.sequence}>
              <div className={c.row}>
                <code>№{n.sequence}</code>
                <b>{names[n.kind] ?? n.kind}</b>
                <small>{n.actor}</small>
                <time>{when(n.at)}</time>
              </div>
              <p>{n.text}</p>
              {n.orderId && (
                <button onClick={() => document.getElementById('order-' + n.orderId)?.scrollIntoView()}>
                  К ордеру {n.orderId}
                </button>
              )}
              {n.attemptId && <small>Попытка {n.attemptId}</small>}
              {n.documentId && (
                <small>
                  Документ{' '}
                  {w?.details.documents?.find((d) => d.id === n.documentId)?.title ?? n.documentId}
                </small>
              )}
              {n.evidence && <code>{n.evidence}</code>}
              {ref && <FileRow file={ref} task={attachments ? t : undefined} />}
            </div>
          )
        })}
      {!archive && !w?.receipts?.length && !w?.deployment && t.status !== 'running' && (
        <div className={c.row}>
          {t.status === 'verified' && (
            <button
              disabled={update.isPending}
              onClick={() => {
                if (confirm('Отозвать реализацию и пересмотреть следующие шаги фичи?'))
                  update.mutate({ revoke: true })
              }}
            >
              Отозвать реализацию
            </button>
          )}
          <button
            data-color="red"
            disabled={update.isPending}
            onClick={() => {
              if (confirm('Отменить задачу и закрыть журнал?')) update.mutate({ cancel: true })
            }}
          >
            Отменить задачу
          </button>
        </div>
      )}
    </section>
  )
}

export function About({ t, items, open, a }: Props & { a?: Attempt }) {
  const cap = useCapabilities(t.projectId)
  const w = t.workspace,
    d = w?.details
  const checks = d?.checklist ?? []
  const links = items.filter(
    (m) =>
      m.taskId !== t.taskId &&
      (t.fields.dependsOn.includes(m.taskId) ||
        m.fields.dependsOn.includes(t.taskId) ||
        d?.related?.includes(m.taskId) ||
        m.workspace?.details.related?.includes(t.taskId)),
  )
  const reason = waitingFor(t, items)
  const href = safeURL(d?.sourceUrl)
  return (
    <div className={s.content + ' ' + c.detail}>
      <FeatureLine t={t} items={items} open={open} />
      {reason && (
        <div className={c.row} data-color={stage(t, items) === 'awaiting' ? 'blue' : 'orange'}>
          <Clock />
          {reason}
        </div>
      )}
      {d && (
        <div className={c.row}>
          <b data-color="iris">P{d.priority}</b>
          {d.kind && <span>{kinds[d.kind] ?? d.kind}</span>}
          {d.area && <span>{d.area}</span>}
          {d.tags?.map((tag) => (
            <code key={tag}>#{tag}</code>
          ))}
          {d.assignee && <span>Ответственный · {d.assignee}</span>}
          {d.due && <span>Срок · {d.due}</span>}
          {cap.data?.workspace && (
            <button
              className={c.jump}
              onClick={() => document.getElementById('journal')?.scrollIntoView()}
            >
              <ScrollText size={14} />К журналу
            </button>
          )}
          {href && (
            <a href={href} target="_blank" rel="noopener noreferrer">
              Источник
            </a>
          )}
        </div>
      )}
      <h3>Описание</h3>
      <TaskText text={t.fields.description || 'Без описания'} />
      {d && (
        <details className={c.fold}>
          <summary>
            Условия исполнения <ChevronDown />
          </summary>
          <p>
            Автономное выполнение ·{' '}
            {d.autonomous === null
              ? 'по правилам проекта'
              : d.autonomous
                ? 'при наличии допуска'
                : 'запрещено'}
          </p>
          <p>{[d.repository, d.branch].filter(Boolean).join(' · ')}</p>
          {d.constraints}
        </details>
      )}
      <h3>Критерии приёмки</h3>
      {t.fields.criteria.length ? (
        <ul>
          {t.fields.criteria.map((x, i) => (
            <li key={i}>{x}</li>
          ))}
        </ul>
      ) : (
        'Не заданы'
      )}
      {!!checks.length && (
        <details className={c.fold} open={checks.length <= 8}>
          <summary>
            <ListChecks />
            Чек-лист · {checks.filter((i) => i.checked).length} из {checks.length}
            <ChevronDown />
          </summary>
          {checks.map((i) => (
            <div key={i.id} className={c.row}>
              <input type="checkbox" checked={i.checked} readOnly aria-label={i.text} />
              {i.text}
              {i.evidence && <code>{i.evidence}</code>}
            </div>
          ))}
        </details>
      )}
      {!!w?.marks?.length && (
        <details className={c.fold}>
          <summary>
            История чек-листа
            <ChevronDown />
          </summary>
          {w.marks
            .slice()
            .reverse()
            .map((m, i) => (
              <p key={i}>
                {when(m.at)} · {m.actor} · {m.removed ? 'Удалён' : m.checked ? 'Выполнен' : 'Открыт'} ·{' '}
                {m.text} {m.evidence}
              </p>
            ))}
        </details>
      )}
      {!!w?.history?.length && (
        <h3 className={c.row}>
          <BookOpen />
          Планы и документы
        </h3>
      )}
      {Array.from(new Set(w?.history?.map((h) => h.id)), (id) => {
        const editions = w!.history!.filter((h) => h.id === id)
        const doc = editions.at(-1)!
        return (
          <details key={id} className={c.fold}>
            <summary>
              {doc.title}{' '}
              {d?.planId === id
                ? '· выбранный план'
                : !d?.documents?.some((x) => x.id === id)
                  ? '· архив'
                  : ''}{' '}
              · v{doc.version}
              <ChevronDown />
            </summary>
            <Edition versions={editions} />
          </details>
        )
      })}
      {!!w?.attachments?.length && <h3>Материалы</h3>}
      {w?.attachments?.map((file) => (
        <FileRow file={file} key={file.id} task={cap.data?.attachments ? t : undefined} />
      ))}
      {cap.data?.workspace && !cap.data.attachments && (
        <AttachmentUnavailable status={cap.data?.attachmentStatus} />
      )}
      <h3>Зависимости и связи</h3>
      {links.map((m) => (
        <button className={s.outline} key={m.taskId} onClick={() => open(m.taskId)}>
          {t.fields.dependsOn.includes(m.taskId)
            ? 'Ждём полного завершения'
            : m.fields.dependsOn.includes(t.taskId)
              ? 'Ждёт закрытия этой задачи'
              : 'Без блокировки'}{' '}
          · {taskName(m)}
        </button>
      ))}
      {t.fields.dependsOn
        .filter((id) => !links.some((m) => m.taskId === id))
        .map((id) => (
          <button key={id} onClick={() => open(id)}>
            {id}
          </button>
        ))}
      {!links.length && !t.fields.dependsOn.length && 'Нет обычных зависимостей'}
      {cap.data?.workspace && <Records t={t} attachments={cap.data.attachments} />}
      {cap.isError ? (
        <ErrorBox error={cap.error} retry={cap.refetch} />
      ) : (
        cap.data && !cap.data.workspace && <small>Планы, материалы и журнал не подключены.</small>
      )}
      {w && (
        <small>
          Автор {w.author} · Создано {when(w.createdAt)} · Обновлено {when(w.updatedAt)}
        </small>
      )}
      <small>
        {t.taskId} · Ревизия {t.revision} · Поколение очереди {t.generation}
      </small>
      {a && (
        <small>
          Попытка {a.attemptId} · Ревизия задачи {a.taskRevision} · Поколение {a.generation} ·{' '}
          {phases[a.status]}
        </small>
      )}
    </div>
  )
}
