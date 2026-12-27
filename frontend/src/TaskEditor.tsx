import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  ClipboardList,
  FileText,
  GitBranch,
  ListChecks,
  Paperclip,
  Settings2,
  SlidersHorizontal,
} from 'lucide-react'
import { api } from './api'
import { mode, Problem, type S, type Task } from './types'
import { Modal, ErrorBox } from './ui'
import { AttachmentUnavailable, FileRow, Upload } from './TaskFiles'
import { MarkdownField } from './TaskText'
import {
  Checklist,
  Documents,
  emptyDetails,
  FeatureSettings,
  Links,
  normalize,
  Settings,
} from './TaskSections'
import {
  members,
  newest,
  number,
  safeURL,
  useCapabilities,
  type Details,
  type FileRef,
} from './taskWorkspace'
import s from './style.module.css'
import c from './task.module.css'

export function useRefresh(p: string) {
  const qc = useQueryClient()
  return (t?: Task) => {
    if (t) qc.setQueryData<Task>(['task', p, t.taskId], (prev) => newest(prev, t))
    void qc.invalidateQueries({ queryKey: ['tasks', p] })
  }
}
type Draft = {
  title: string
  description: string
  criteria: string
  deps: string[]
  details: Details
  full: boolean
  files: FileRef[]
  detach: string[]
  lines: string
  revision?: string
  version?: number
  taskId?: string
  replay?: boolean
}
function restore(key: string): Draft | undefined {
  try {
    return JSON.parse(sessionStorage.getItem(key) ?? 'null') ?? undefined
  } catch {
    return undefined
  }
}
const sections = [
  ['Основное', ClipboardList],
  ['Исполнение', Settings2],
  ['Чек-лист', ListChecks],
  ['Планы и документы', FileText],
  ['Материалы', Paperclip],
  ['Фича и связи', GitBranch],
] as const
export const completedNote = 'Завершённую задачу нельзя изменить. Для новых требований создайте задачу.'

export function Editor({
  p,
  t,
  items,
  done,
  close,
}: {
  p: string
  t?: Task
  items: Task[]
  done: (t: Task) => void
  close: () => void
}) {
  const key = 'forge:' + mode + ':task-draft:v1:' + p + ':' + (t?.taskId ?? 'new')
  const [saved, saveDraft] = useState(() => restore(key))
  const [base, setBase] = useState(t)
  const [draft, setDraft] = useState<Draft>(() => ({
    title: t?.fields.title ?? '',
    description: t?.fields.description ?? '',
    criteria: t?.fields.criteria.join('\n') ?? '',
    deps: t?.fields.dependsOn ?? [],
    details: t?.workspace?.details ?? emptyDetails,
    full: !!t?.workspace?.version,
    files: [],
    detach: [],
    lines: '',
  }))
  const [section, go] = useState(0)
  const [uploading, busy] = useState(false)
  const [storageError, fail] = useState('')
  const patch = (d: Partial<Draft>) => setDraft((prev) => ({ ...prev, ...d }))
  const { title, description, criteria, deps, details: d, full, files, detach, lines } = draft
  const props = { d, patch: (delta: Partial<Details>) => patch({ details: { ...d, ...delta } }) }
  const other = items.filter((x) => x.taskId !== base?.taskId)
  const cap = useCapabilities(p)
  const extended = !!cap.data?.workspace && (!!base || cap.data.fullCreate === true)
  const refresh = useRefresh(p)
  const save = useMutation({
    mutationFn: async () => {
      const fields: S['TaskFields'] = {
        title: title.trim(),
        description,
        criteria: criteria
          .split('\n')
          .map((x) => x.trim())
          .filter(Boolean),
        dependsOn: deps,
      }
      if (!full) return api.save(p, fields, base)
      if (!extended) throw new Error('Для этого черновика требуется полный редактор.')
      const details = normalize(d)
      return base
        ? api.amend(base, { fields, details, attachments: files, detachIds: detach }, draft.replay)
        : api.createFull(p, fields, details, files, !!draft.replay)
    },
    onError: (err) => {
      if (full) patch({ replay: err instanceof Problem && err.code === 'outcome_unknown' })
    },
    onSuccess: (v) => {
      sessionStorage.removeItem(key)
      refresh(v)
      done(v)
    },
  })
  const reload = useMutation({
    mutationFn: () => api.task(p, base!.taskId),
    onSuccess: (v) => {
      setBase(v)
      refresh(v)
      save.reset()
      patch({
        replay: false,
        files: files.filter((x) => !v.workspace?.attachments?.some((a) => x.id === a.id)),
        detach: detach.filter((id) => v.workspace?.attachments?.some((a) => id === a.id)),
      })
    },
  })
  const resume = useMutation({
    mutationFn: async () => (saved?.taskId ? api.task(p, saved.taskId) : t),
    onSuccess: (card) => {
      if (!saved) return
      setBase(
        card && saved.revision
          ? {
              ...card,
              revision: saved.revision,
              workspace: card.workspace ? { ...card.workspace, version: saved.version ?? 0 } : undefined,
            }
          : card,
      )
      setDraft(saved)
      saveDraft(undefined)
      go(0)
    },
  })
  function keep() {
    try {
      sessionStorage.setItem(
        key,
        JSON.stringify({
          ...draft,
          taskId: base?.taskId,
          version: base?.workspace?.version,
          revision: base?.revision,
        }),
      )
      close()
    } catch {
      fail('Не удалось сохранить черновик в этой вкладке.')
    }
  }
  const f = d.feature
  const counts = [
    0,
    0,
    d.checklist?.length,
    d.documents?.length,
    (base?.workspace?.attachments?.length ?? 0) + files.length - detach.length,
    d.related?.length,
  ]
  const invalid = draft.replay
    ? ''
    : criteria.split('\n').some((x) => x.length > 1024)
      ? 'Один критерий может содержать до 1024 символов.'
      : full &&
          f &&
          (!f.title.trim() ||
            !f.branch.trim() ||
            /\s/.test(f.branch) ||
            !Number.isInteger(f.size) ||
            f.size < 1 ||
            f.size > 256 ||
            members(f, other)[f.position - 1])
        ? 'Укажите имя, ветку без пробелов и свободный шаг фичи.'
        : full &&
            f &&
            f.policy !== 'immediate' &&
            members(f, other).some((m) => m && deps.includes(m.taskId))
          ? 'Цикл ожидания. Уберите зависимость от закрытия участника общей выкладки.'
          : full && d.sourceUrl && !safeURL(d.sourceUrl)
            ? 'Укажите адрес источника HTTP или HTTPS без данных входа.'
            : full && d.documents?.some((doc) => !doc.title.trim())
              ? 'Укажите заголовки всех документов.'
              : full && lines.trim()
                ? 'Нажмите «Добавить пункты» в чек-листе или очистите поле.'
                : full && d.checklist?.some((x) => !x.text.trim() || x.text.length > 2048)
                  ? 'Укажите текст каждого пункта до 2048 символов.'
                  : ''
  const conflict = save.error instanceof Problem && save.error.code === 'revision_conflict'
  const locked = !!base && ['running', 'verified', 'done', 'cancelled'].includes(base.status)
  const pending = uploading || save.isPending || resume.isPending || reload.isPending
  const blocked =
    !!invalid || pending || (locked && !draft.replay) || conflict || !title.trim() || (full && !extended)
  return (
    <Modal
      title={t ? 'Изменить ' + number(t) : 'Новая задача'}
      close={() => {
        if (!pending) close()
      }}
    >
      <form
        className={s.form + ' ' + c.editor}
        data-full={full}
        onSubmit={(e) => {
          e.preventDefault()
          if (!blocked) save.mutate()
        }}
      >
        {saved && (
          <div className={s.notice}>
            <div className={c.row}>
              Черновик этой вкладки · {saved.title}
              <button type="button" disabled={pending} onClick={() => resume.mutate()}>
                Восстановить
              </button>
              <button
                type="button"
                disabled={pending}
                onClick={() => {
                  sessionStorage.removeItem(key)
                  saveDraft(undefined)
                }}
              >
                Забыть
              </button>
            </div>
          </div>
        )}
        <div className={c.layout}>
          {full && (
            <div className={c.menu}>
              <small>{p}</small>
              {sections.map(([name, Icon], i) => (
                <button
                  type="button"
                  key={name}
                  disabled={pending}
                  aria-pressed={section === i}
                  onClick={() => go(i)}
                >
                  <Icon />
                  {name}
                  {counts[i] ? <small>{counts[i]}</small> : null}
                </button>
              ))}
            </div>
          )}
          <fieldset key={section} disabled={save.isPending || draft.replay} className={c.canvas}>
            {section === 0 && (
              <>
                <label>
                  Название
                  <input
                    autoFocus
                    required
                    maxLength={512}
                    value={title}
                    onChange={(e) => patch({ title: e.target.value })}
                  />
                </label>
                <MarkdownField
                  label="Описание"
                  value={description}
                  change={(description) => patch({ description })}
                  rows={full ? 8 : 3}
                />
                <label>
                  Критерии приёмки
                  <textarea
                    rows={3}
                    placeholder="Каждый критерий с новой строки"
                    value={criteria}
                    onChange={(e) => patch({ criteria: e.target.value })}
                  />
                </label>
                <Links
                  title="Зависимости до полного завершения"
                  values={deps}
                  change={(deps) => patch({ deps })}
                  items={other}
                />
                {!full && (
                  <button
                    className={s.outline}
                    type="button"
                    disabled={!extended}
                    onClick={() => patch({ full: true })}
                  >
                    <SlidersHorizontal />
                    Полный редактор
                  </button>
                )}
                {!full && extended && (
                  <small>Чек-лист, планы, материалы, фича и условия выполнения</small>
                )}
              </>
            )}
            {section === 1 && <Settings {...props} />}
            {section === 2 && <Checklist {...props} lines={lines} edit={(lines) => patch({ lines })} />}
            {section === 3 && <Documents {...props} />}
            {section === 4 && (
              <>
                {cap.data?.attachments ? (
                  <Upload project={p} busy={busy} add={(file) => patch({ files: [...files, file] })} />
                ) : (
                  <AttachmentUnavailable status={cap.data?.attachmentStatus} />
                )}
                {base?.workspace?.attachments?.map((a) =>
                  detach.includes(a.id) ? (
                    <button
                      key={a.id}
                      type="button"
                      onClick={() => patch({ detach: detach.filter((x) => x !== a.id) })}
                    >
                      Вернуть {a.name}
                    </button>
                  ) : (
                    <FileRow
                      key={a.id}
                      file={a}
                      task={cap.data?.attachments ? base : undefined}
                      remove={
                        !cap.data?.attachments ||
                        base.workspace?.journal?.some((n) => n.attachmentId === a.id)
                          ? undefined
                          : () => patch({ detach: [...detach, a.id] })
                      }
                    />
                  ),
                )}
                {files.map((a) => (
                  <FileRow
                    key={a.id}
                    file={a}
                    remove={() => patch({ files: files.filter((x) => x.id !== a.id) })}
                  />
                ))}
              </>
            )}
            {section === 5 && <FeatureSettings {...props} items={other} />}
          </fieldset>
        </div>
        {cap.isError ? (
          <small>
            {cap.error instanceof Problem && cap.error.code === 'forbidden'
              ? 'Нет доступа к расширениям.'
              : 'Не удалось проверить возможности проекта.'}
          </small>
        ) : (
          cap.data && !extended && <small>Доступны базовые поля. Полный редактор не подключён.</small>
        )}
        {invalid && <small data-color="orange">{invalid}</small>}
        {storageError && <p role="alert">{storageError}</p>}
        {save.error && <ErrorBox error={save.error} />}
        {draft.replay && <small>Изменения приостановлены до сверки с исходным ключом.</small>}
        {conflict && base && (
          <button type="button" disabled={pending} onClick={() => reload.mutate()}>
            Перечитать версию, сохранив черновик
          </button>
        )}
        {reload.error && <ErrorBox error={reload.error} />}
        {resume.error && <ErrorBox error={resume.error} />}
        {reload.data && (
          <div className={s.notice + ' ' + c.compare}>
            Текущая версия {base!.revision} · {base!.fields.title}
            <p>{base!.fields.description}</p>
            {base!.fields.criteria.join(' · ')}
            <p>Зависимости · {base!.fields.dependsOn.join(', ') || 'нет'}</p>
            {full && base?.workspace && (
              <details>
                <summary>Показать текущие параметры</summary>
                <pre>{JSON.stringify(base.workspace.details, null, 2)}</pre>
              </details>
            )}
            {locked
              ? 'Эта версия недоступна для изменения.'
              : 'Сохранение заменит эту версию вашим текстом.'}
          </div>
        )}
        <div className={c.actions}>
          <button
            type="button"
            title="Оставить черновик в этой вкладке"
            disabled={pending}
            onClick={keep}
          >
            В черновики
          </button>
          <span className={s.spacer} />
          <button type="button" disabled={pending} onClick={close}>
            Отмена
          </button>
          <button className={s.primary} disabled={blocked}>
            {draft.replay ? 'Сверить сохранение' : base ? 'Сохранить' : 'Создать задачу'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
