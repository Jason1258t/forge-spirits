import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type ReactNode } from 'react'
import {
  ArrowLeft,
  ChevronDown,
  ClipboardList,
  FileCheck2,
  Filter,
  History,
  MessagesSquare,
  Pencil,
  Play,
  Search,
  Trash2,
} from 'lucide-react'
import { reconcileAttempt, sameAttempt } from './attempt'
import { api } from './api'
import { Editor, useRefresh, completedNote } from './TaskEditor'
export { Editor } from './TaskEditor'
import { About } from './TaskDetail'
import { newest, number, stage, waitingFor } from './taskWorkspace'
import { type Attempt, type S, type Task, type Worker } from './types'
import { Badge, Connection, ErrorBox, Loading, Modal, phases, Select, states } from './ui'
import { Report } from './Report'
import { Session } from './Session'
import { Roster, WorkerCard, NoWorkers } from './Workers'
import type { Link } from './stream'
import s from './style.module.css'

export function TaskList({
  items,
  selected,
  open,
  link,
}: {
  items: Task[]
  selected?: string
  open: (id: string) => void
  link: { status: Link; retry: () => void }
}) {
  const [filter, set] = useState('')
  const [query, search] = useState('')

  const visible = items.filter(
    (t) =>
      (!filter || stage(t, items) === filter) &&
      [
        t.taskId,
        number(t),
        t.fields.title,
        t.fields.description,
        t.workspace?.details.feature?.title,
        t.workspace?.details.tags?.join(' '),
      ]
        .join(' ')
        .toLowerCase()
        .includes(query.toLowerCase()),
  )
  return (
    <aside
      className={s.sidebar}
      onKeyDown={(e) => {
        if (e.key === 'Escape') search('')
      }}
    >
      <div className={s.between}>
        <h2>
          Задачи <small className={s.count}>{items.length}</small>
        </h2>
        <Select
          label="Фильтр задач"
          value={filter}
          onChange={set}
          content={<Filter data-color={filter ? 'iris' : ''} />}
        >
          <option value="">Все статусы</option>
          {Object.entries(states).map(([v, [text]]) => (
            <option key={v} value={v}>
              {text}
            </option>
          ))}
        </Select>
      </div>
      <label className={s.search}>
        <Search />
        <input
          type="search"
          aria-label="Поиск задач"
          placeholder="Поиск задач"
          value={query}
          onChange={(e) => search(e.target.value)}
        />
        <kbd>/</kbd>
      </label>
      {link.status !== 'На связи' && <Connection label="Задачи" link={link} />}
      <div className={s.groups}>
        {(Object.keys(states) as (keyof typeof states)[]).map((status) => {
          const group = visible
            .filter((t) => stage(t, items) === status)
            .sort((a, b) => b.taskId.localeCompare(a.taskId, undefined, { numeric: true }))
          const [label, Icon, color] = states[status]
          return group.length ? (
            <details key={status} open>
              <summary>
                <Icon size={16} data-color={color} />
                {label}
                <small>{group.length}</small>
                <ChevronDown size={14} />
              </summary>
              {group.map((t) => (
                <button
                  key={t.taskId}
                  aria-current={selected === t.taskId}
                  className={s.task}
                  onClick={() => open(t.taskId)}
                >
                  <code title={t.taskId}>{number(t)}</code>
                  <span>{t.fields.title}</span>
                  {t.workspace && (
                    <small>
                      P{t.workspace.details.priority}{' '}
                      {t.workspace.details.checklist?.length
                        ? ' · ' +
                          t.workspace.details.checklist.filter((x) => x.checked).length +
                          '/' +
                          t.workspace.details.checklist.length
                        : ''}{' '}
                      {t.workspace.details.feature ? ' · ' + t.workspace.details.feature.title : ''}
                    </small>
                  )}
                  {waitingFor(t, items) && <small data-color="orange">{waitingFor(t, items)}</small>}
                </button>
              ))}
            </details>
          ) : null
        })}
        {!visible.length && (
          <div className={s.empty}>
            {items.length ? 'Задачи не найдены' : 'Задач пока нет'}
            {items.length > 0 && (
              <button
                onClick={() => {
                  set('')
                  search('')
                }}
              >
                Сбросить фильтры
              </button>
            )}
          </div>
        )}
      </div>
    </aside>
  )
}
export function Detail({
  p,
  id,
  items,
  workers,
  open,
  pick,
  back,
  workerError,
}: {
  p: string
  id: string
  items: Task[]
  workers: Worker[]
  open: (id: string) => void
  pick: (w: string) => void
  back: () => void
  workerError: ReactNode
}) {
  const qc = useQueryClient()
  const task = useQuery({
    queryKey: ['task', p, id],
    queryFn: async ({ queryKey }) => {
      const current = await api.task(p, id)
      const last = qc.getQueryData<Task>(queryKey)
      return newest(last, current)
    },
  })
  const key = (a: Attempt) => a.workerId + '/' + a.attemptId
  const attempts = useQuery({
    queryKey: ['attempts', p, id],
    queryFn: async ({ queryKey }) => {
      const page = await api.attempts(p, id)
      const last = qc.getQueryData<S['AttemptPage']>(queryKey)
      const previous = new Map(last?.items.map((a) => [key(a), a]))
      return { ...page, items: page.items.map((a) => reconcileAttempt(previous.get(key(a)), a)) }
    },
  })
  const [choice, choose] = useState('')
  const [session, switchSession] = useState('')
  const [tab, go] = useState<string>()
  const [edit, editing] = useState<Task>()
  const [remove, deleting] = useState<Task>()
  const list = attempts.error
    ? []
    : (attempts.data?.items ?? [])
        .filter((a) => a.projectId === p && a.taskId === id)
        .sort((a, b) => b.generation - a.generation)
  const selected = list.find((a) => key(a) === choice) ?? list[0]
  const attempt = useQuery({
    queryKey: [
      'attempt',
      selected?.workerId,
      selected?.attemptId,
      p,
      id,
      selected?.generation,
      selected?.taskRevision,
    ],
    queryFn: async ({ queryKey }) => {
      const current = await api.attempt(selected.workerId, selected.attemptId)
      return reconcileAttempt(qc.getQueryData<Attempt>(queryKey), current)
    },
    enabled: !!selected,
  })
  const data = attempt.data
  const a =
    data && selected && !attempt.error && sameAttempt(selected, data)
      ? reconcileAttempt(selected, data)
      : undefined
  const sid = a?.sessionIds.find((x) => x === session) ?? a?.sessionIds.at(-1)
  const w = workers.find((x) => x.workerId === a?.workerId)
  // A machine can publish the first attempt after TaskService announced running.
  // Subscribe before assignment, without granting cancellation on an unrelated worker.
  const observed = w ?? (workers.length === 1 && !a ? workers[0] : undefined)
  const waiting =
    task.data &&
    ['running', 'review', 'verified', 'done', 'failed', 'cancelled'].includes(task.data.status) &&
    (!list.length || list[0].generation < task.data.generation)
  const { refetch: readAttempts } = attempts
  useEffect(() => {
    if (!waiting || attempts.error) return
    const timers = [500, 1500, 3500].map((delay) =>
      window.setTimeout(() => {
        if (!document.hidden) void readAttempts({ cancelRefetch: false })
      }, delay),
    )
    return () => timers.forEach(clearTimeout)
  }, [waiting, attempts.error, readAttempts, task.data?.revision])
  const visible = tab ?? (selected ? 'session' : 'about')
  const refresh = useRefresh(p)
  const queue = useMutation({ mutationFn: api.queue, onSuccess: (v) => refresh(v) })
  const del = useMutation({
    mutationFn: api.remove,
    onSuccess: () => {
      qc.setQueryData<S['TaskPage']>(
        ['tasks', p],
        (old) => old && { ...old, items: old.items.filter((x) => x.taskId !== id) },
      )
      refresh()
      back()
    },
  })
  if (task.error)
    return (
      <div className={s.panel}>
        <button onClick={back}>К списку</button>
        <ErrorBox error={task.error} retry={task.refetch} />
      </div>
    )
  if (!task.data) return <Loading />
  const t = task.data
  if (t.projectId !== p || t.taskId !== id)
    return <ErrorBox error={new Error('Карточка другой задачи')} />
  const failure = attempts.error ?? attempt.error
  const tabs = [
    ['about', 'Задача', ClipboardList],
    ['session', 'Живая сессия', MessagesSquare],
    ['report', 'Отчёт', FileCheck2],
  ] as const
  return (
    <>
      <article className={s.detail}>
        <div className={s.top}>
          <div className={s.flex}>
            <button className={s.back} aria-label="К списку" onClick={back}>
              <ArrowLeft />
            </button>
            <code title={t.taskId}>{number(t)}</code>
            <Badge status={stage(t, items)} />
            <span className={s.spacer} />
            {['pending', 'failed'].includes(t.status) && (
              <button disabled={queue.isPending} className={s.primary} onClick={() => queue.mutate(t)}>
                <Play />В очередь
              </button>
            )}
            <button
              aria-label="Изменить"
              aria-describedby={t.status === 'done' ? 'completed-note' : undefined}
              disabled={['running', 'verified', 'cancelled', 'done'].includes(t.status)}
              onClick={() => editing(t)}
            >
              <Pencil />
            </button>
            <button
              aria-label="Удалить"
              disabled={
                t.workspace
                  ? t.status !== 'pending' || t.workspace.version !== 0
                  : ['running', 'verified'].includes(t.status)
              }
              onClick={() => deleting(t)}
            >
              <Trash2 />
            </button>
          </div>
          <h1>{t.fields.title}</h1>
          {t.status === 'done' && <small id="completed-note">{completedNote}</small>}
          {queue.error && (
            <ErrorBox
              error={queue.error}
              retry={() => {
                void task.refetch()
                queue.reset()
              }}
            />
          )}
          <div className={s.tabs}>
            {tabs.map(([v, title, Icon]) => (
              <button key={v} aria-pressed={visible === v} onClick={() => go(v)}>
                <Icon />
                {title}
                {v === 'session' && a && a.status === 'running' && (
                  <i className={s.dot} data-color="green" />
                )}
              </button>
            ))}
            <span className={s.spacer} />
            {selected && (
              <Select
                label="Попытка"
                value={key(selected)}
                onChange={(v) => {
                  choose(v)
                  switchSession('')
                }}
                content={
                  <>
                    <History />
                    Попытка {list.length - list.indexOf(selected)}
                  </>
                }
              >
                {list.map((x, i) => (
                  <option key={key(x)} value={key(x)}>
                    Попытка {list.length - i} · {phases[x === selected && a ? a.status : x.status]} ·{' '}
                    {x.attemptId}
                  </option>
                ))}
              </Select>
            )}
          </div>
        </div>
        {sid && a && a.sessionIds.length > 1 && visible === 'session' && (
          <Select label="Сессия" value={sid} onChange={switchSession} content={sid}>
            {a.sessionIds.map((x) => (
              <option key={x}>{x}</option>
            ))}
          </Select>
        )}
        {visible === 'about' ? (
          <>
            {attempts.error && <ErrorBox error={attempts.error} retry={attempts.refetch} />}
            <About t={t} items={items} open={open} a={a} />
          </>
        ) : failure ? (
          <ErrorBox
            error={failure}
            retry={() => {
              void attempts.refetch()
              if (selected) void attempt.refetch()
            }}
          />
        ) : attempts.isLoading || attempt.isLoading ? (
          <Loading />
        ) : !selected ? (
          <div className={s.empty}>
            {waiting ? 'Ожидаем данные попытки' : 'Попыток пока нет'}
            <button onClick={() => void readAttempts()}>Обновить попытки</button>
          </div>
        ) : !a ? (
          <p className={s.empty}>Данные попытки не совпадают</p>
        ) : visible === 'report' ? (
          <Report a={a} task={t} key={key(a)} />
        ) : sid ? (
          <Session
            key={key(a) + '/' + sid + '/' + (w?.epoch ?? '') + '/' + a.status}
            a={a}
            id={sid}
            name={w?.name ?? a.workerId}
            online={w?.eventsOnline ?? false}
          />
        ) : (
          <p className={s.empty}>Сессий пока нет</p>
        )}
        {edit && (
          <Editor
            p={p}
            t={edit}
            items={items}
            close={() => editing(undefined)}
            done={() => editing(undefined)}
          />
        )}
        {remove && (
          <Modal title="Удалить задачу?" close={() => deleting(undefined)}>
            <p>{remove.fields.title}</p>
            {del.error && <ErrorBox error={del.error} />}
            <div className={s.end}>
              <button onClick={() => deleting(undefined)}>Назад</button>
              <button className={s.danger} disabled={del.isPending} onClick={() => del.mutate(remove)}>
                Подтвердить удаление
              </button>
            </div>
          </Modal>
        )}
      </article>
      <aside className={s.right}>
        {workerError ??
          (!workers.length ? (
            <NoWorkers />
          ) : (
            <>
              {observed && (
                <WorkerCard id={observed.workerId} key={observed.workerId} a={a} open={pick} />
              )}
              <Roster workers={workers} omit={observed?.workerId} pick={pick} />
            </>
          ))}
      </aside>
    </>
  )
}
