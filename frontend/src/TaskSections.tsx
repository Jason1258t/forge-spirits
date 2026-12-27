import { useState } from 'react'
import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  FilePlus2,
  GitBranch,
  ListPlus,
  Plus,
  Trash2,
} from 'lucide-react'
import type { Task } from './types'
import {
  kinds,
  members,
  policies,
  taskName,
  type Details,
  type Doc,
  type Feature,
  type Item,
} from './taskWorkspace'
import { MarkdownField } from './TaskText'
import s from './style.module.css'
import c from './task.module.css'

type Props = { d: Details; patch: (d: Partial<Details>) => void }
export const emptyDetails: Details = {
  kind: '',
  area: '',
  priority: 2,
  assignee: '',
  due: '',
  branch: '',
  repository: '',
  sourceUrl: '',
  constraints: '',
  autonomous: null,
  tags: [],
  related: [],
  checklist: [],
  documents: [],
  planId: '',
  feature: null,
  orders: [],
}
export function normalize(d: Details) {
  function clean(values: string[] | null) {
    return Array.from(new Set(values?.map((x) => x.trim()).filter(Boolean)))
  }
  return {
    ...d,
    tags: clean(d.tags),
    orders: clean(d.orders),
    branch: d.feature?.branch ?? d.branch,
    documents:
      d.documents?.map((doc) => ({
        ...doc,
        stages: doc.stages?.map((x) => x.trim()).filter(Boolean) ?? [],
      })) ?? [],
  }
}
export function Settings({ d, patch }: Props) {
  return (
    <>
      <div className={c.pair}>
        <label>
          Тип задачи
          <select value={d.kind} onChange={(e) => patch({ kind: e.target.value })}>
            <option value="">Не указан</option>
            {d.kind && !kinds[d.kind] && <option>{d.kind}</option>}
            {Object.entries(kinds).map(([v, name]) => (
              <option key={v} value={v}>
                {name}
              </option>
            ))}
          </select>
        </label>
        <label>
          Приоритет
          <select value={d.priority} onChange={(e) => patch({ priority: Number(e.target.value) })}>
            {[0, 1, 2, 3, 4, 5].map((i) => (
              <option key={i} value={i}>
                P{i}
              </option>
            ))}
          </select>
        </label>
        <label>
          Область
          <input value={d.area} onChange={(e) => patch({ area: e.target.value })} />
        </label>
        <label>
          Ответственный
          <input value={d.assignee} onChange={(e) => patch({ assignee: e.target.value })} />
        </label>
        <label>
          Срок
          <input type="date" value={d.due} onChange={(e) => patch({ due: e.target.value })} />
        </label>
        <label>
          Метки через запятую
          <input
            value={d.tags?.join(',') ?? ''}
            onChange={(e) => patch({ tags: e.target.value.split(',') })}
          />
        </label>
        <label>
          Репозиторий
          <input value={d.repository} onChange={(e) => patch({ repository: e.target.value })} />
        </label>
        <label>
          Ветка разработки
          <input
            value={d.feature?.branch ?? d.branch}
            readOnly={!!d.feature}
            onChange={(e) => patch({ branch: e.target.value })}
          />
        </label>
      </div>
      <label>
        Ссылка на источник
        <input
          type="url"
          value={d.sourceUrl}
          placeholder="https://"
          onChange={(e) => patch({ sourceUrl: e.target.value })}
        />
      </label>
      <label>
        Автономное выполнение
        <select
          value={String(d.autonomous)}
          onChange={(e) =>
            patch({ autonomous: e.target.value === 'null' ? null : e.target.value === 'true' })
          }
        >
          <option value="null">По правилам проекта</option>
          <option value="true">Разрешить при наличии допуска</option>
          <option value="false">Запретить</option>
        </select>
      </label>
      <label>
        Условия и ограничения
        <textarea
          rows={3}
          value={d.constraints}
          onChange={(e) => patch({ constraints: e.target.value })}
        />
      </label>
    </>
  )
}

export function Links({
  items,
  values,
  change,
  title,
}: {
  items: Task[]
  values: string[]
  change: (v: string[]) => void
  title: string
}) {
  return (
    <details>
      <summary>
        {title} · {values.length}
        <ChevronDown />
      </summary>
      <div className={s.deps}>
        {items.length === 0 && <small>В проекте пока нет других задач.</small>}
        {items.map((t) => (
          <label key={t.taskId}>
            <input
              type="checkbox"
              checked={values.includes(t.taskId)}
              onChange={(e) =>
                change(e.target.checked ? [...values, t.taskId] : values.filter((v) => v !== t.taskId))
              }
            />
            {taskName(t)}
          </label>
        ))}
      </div>
    </details>
  )
}

export function FeatureSettings({ items, d, patch }: Props & { items: Task[] }) {
  const f = d.feature
  const options = new Map<string, Feature>()
  for (const t of items) {
    const g = t.workspace?.details.feature
    if (g) options.set(g.id, g)
  }
  function select(id: string) {
    const shared = options.get(id)
    const feature: Feature | null = shared
      ? { ...shared, position: 1 + members(shared, items).findIndex((t) => !t) }
      : id
        ? {
            id: crypto.randomUUID(),
            title: '',
            policy: 'together',
            branch: d.branch,
            position: 1,
            size: 3,
          }
        : null
    patch({ feature })
  }
  const locked = !!f && options.has(f.id)
  return (
    <>
      <label>
        Фича
        <select value={f ? (locked ? f.id : '+') : ''} onChange={(e) => select(e.target.value)}>
          <option value="">Самостоятельная задача</option>
          <option value="+">Новая фича</option>
          {Array.from(options.values(), (g) => (
            <option key={g.id} value={g.id} disabled={members(g, items).every(Boolean)}>
              {g.title} · {g.branch}
            </option>
          ))}
        </select>
      </label>
      {f && (
        <>
          <div className={c.row} data-color="iris">
            <GitBranch />
            Последовательная работа в одной ветке
          </div>
          <label>
            Имя фичи
            <input
              value={f.title}
              disabled={locked}
              onChange={(e) => patch({ feature: { ...f, title: e.target.value } })}
            />
          </label>
          <label>
            Ветка фичи
            <input
              value={f.branch}
              disabled={locked}
              onChange={(e) => patch({ feature: { ...f, branch: e.target.value } })}
            />
          </label>
          <div className={c.pair}>
            <label>
              Всего задач
              <input
                type="number"
                disabled={locked}
                min={1}
                max={256}
                value={f.size || ''}
                onChange={(e) => {
                  const size = Number(e.target.value)
                  patch({ feature: { ...f, size, position: Math.max(1, Math.min(f.position, size)) } })
                }}
              />
            </label>
            <label>
              Шаг задачи
              <select
                value={f.position}
                onChange={(e) => patch({ feature: { ...f, position: Number(e.target.value) } })}
              >
                {members(f, items).map((t, i) => (
                  <option key={i} value={i + 1} disabled={!!t}>
                    {i + 1}
                    {t ? ' · ' + t.fields.title : ''}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <label>
            Выкладка
            <select
              disabled={locked}
              value={f.policy}
              onChange={(e) => patch({ feature: { ...f, policy: e.target.value as Feature['policy'] } })}
            >
              {Object.entries(policies).map(([id, name]) => (
                <option key={id} value={id}>
                  {name}
                </option>
              ))}
            </select>
          </label>
          <small>
            Шаг начнётся после проверки и коммита предыдущего. Добавьте зависимость только если нужно
            дождаться полного закрытия. Для всей фичи ордер deploy обязателен.
          </small>
        </>
      )}
      <label>
        Дополнительные ордера
        <input
          value={d.orders?.join(',') ?? ''}
          placeholder="ID через запятую"
          onChange={(e) => patch({ orders: e.target.value.split(',') })}
        />
      </label>
      <Links
        title="Связи без блокировки"
        items={items}
        values={d.related ?? []}
        change={(related) => patch({ related })}
      />
    </>
  )
}

export function Checklist({
  d,
  patch,
  lines,
  edit,
}: Props & { lines: string; edit: (s: string) => void }) {
  const list = d.checklist ?? []
  const entries = lines
    .split('\n')
    .map((x) => x.trim())
    .filter(Boolean)
  const update = (id: string, v: Partial<Item>) =>
    patch({ checklist: list.map((i) => (i.id === id ? { ...i, ...v } : i)) })
  function move(i: number, j: number) {
    const copy = list.slice()
    ;[copy[i], copy[j]] = [copy[j], copy[i]]
    patch({ checklist: copy })
  }
  function add() {
    patch({
      checklist: [
        ...list,
        ...entries.map((text) => ({ id: crypto.randomUUID(), text, checked: false, evidence: '' })),
      ],
    })
    edit('')
  }
  return (
    <>
      <small>Чек-лист описывает ход работы. Критерии приёмки задаются отдельно.</small>
      <label>
        Новые пункты
        <textarea
          rows={3}
          placeholder="Каждый пункт с новой строки"
          value={lines}
          onChange={(e) => edit(e.target.value)}
        />
      </label>
      <div className={s.between}>
        <small>
          Выполнено {list.filter((x) => x.checked).length} из {list.length}
        </small>
        <button
          type="button"
          className={s.outline}
          disabled={!entries.length || entries.length + list.length > 1000}
          onClick={add}
        >
          <ListPlus />
          Добавить пункты{entries.length ? ' · ' + entries.length : ''}
        </button>
      </div>
      {list.map((i, n) => (
        <div className={c.item} key={i.id}>
          <input
            type="checkbox"
            aria-label={'Выполнено · ' + (n + 1)}
            checked={i.checked}
            onChange={(e) => update(i.id, { checked: e.target.checked })}
          />
          <div>
            <textarea
              rows={2}
              value={i.text}
              aria-label={'Пункт ' + (n + 1)}
              maxLength={2048}
              onChange={(e) => update(i.id, { text: e.target.value })}
            />
            <input
              aria-label={'Доказательство ' + (n + 1)}
              value={i.evidence}
              maxLength={1024}
              placeholder="Ссылка на доказательство"
              onChange={(e) => update(i.id, { evidence: e.target.value })}
            />
          </div>
          <div className={c.row}>
            <button type="button" disabled={!n} aria-label="Выше" onClick={() => move(n, n - 1)}>
              <ArrowUp />
            </button>
            <button
              type="button"
              disabled={n === list.length - 1}
              aria-label="Ниже"
              onClick={() => move(n, n + 1)}
            >
              <ArrowDown />
            </button>
            <button
              type="button"
              aria-label="Удалить пункт"
              onClick={() => patch({ checklist: list.filter((x) => x.id !== i.id) })}
            >
              <Trash2 />
            </button>
          </div>
        </div>
      ))}
    </>
  )
}

export function Documents({ d, patch }: Props) {
  const docs = d.documents ?? []
  const [selected, select] = useState('')
  const doc = docs.find((doc) => doc.id === selected) ?? docs[0]
  function add(kind: Doc['kind']) {
    const id = crypto.randomUUID()
    patch({
      documents: [...docs, { id, kind, title: '', body: '', stages: [] }],
      planId: kind === 'plan' && !d.planId ? id : d.planId,
    })
    select(id)
  }
  const update = (text: Partial<Doc>) =>
    patch({ documents: docs.map((item) => (item === doc ? { ...item, ...text } : item)) })
  return (
    <>
      <div className={c.row}>
        <button type="button" className={s.outline} onClick={() => add('plan')}>
          <Plus />
          Добавить план
        </button>
        <button type="button" className={s.outline} onClick={() => add('document')}>
          <FilePlus2 />
          Добавить документ
        </button>
      </div>
      <label>
        План для исполнителя
        <select value={d.planId} onChange={(e) => patch({ planId: e.target.value })}>
          <option value="">Не выбран</option>
          {docs
            .filter((x) => x.kind === 'plan')
            .map((x, i) => (
              <option key={x.id} value={x.id}>
                {x.title || 'План ' + (i + 1)}
              </option>
            ))}
        </select>
      </label>
      {doc && (
        <div className={c.stack} key={doc.id}>
          <div className={c.row}>
            <select
              aria-label="Редактируемый документ"
              value={doc.id}
              onChange={(e) => select(e.target.value)}
            >
              {docs.map((x, i) => (
                <option key={x.id} value={x.id}>
                  {i + 1}. {x.kind === 'plan' ? 'План' : 'Документ'} · {x.title}
                </option>
              ))}
            </select>
            <button
              type="button"
              aria-label="Удалить документ"
              onClick={() => {
                if (!doc.body || confirm('Убрать документ из карточки?'))
                  patch({
                    documents: docs.filter((x) => x !== doc),
                    planId: d.planId === doc.id ? '' : d.planId,
                  })
              }}
            >
              <Trash2 />
            </button>
          </div>
          <label>
            Заголовок
            <input
              maxLength={512}
              value={doc.title}
              onChange={(e) => update({ title: e.target.value })}
            />
          </label>
          <MarkdownField
            label="Содержание"
            value={doc.body}
            change={(body) => update({ body })}
            limit={262144}
            rows={7}
          />
          {doc.kind === 'plan' && (
            <label>
              Этапы
              <textarea
                rows={3}
                value={doc.stages?.join('\n') ?? ''}
                onChange={(e) => update({ stages: e.target.value.split('\n') })}
                placeholder="Каждый этап с новой строки"
              />
            </label>
          )}
        </div>
      )}
    </>
  )
}
