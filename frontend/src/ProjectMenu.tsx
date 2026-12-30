import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ArchiveRestore, Check, ChevronDown, Folder, FolderOpen, Layers3 } from 'lucide-react'
import { api } from './api'
import { demo, type S } from './types'
import { reflectPointer } from './ui'
import s from './style.module.css'

type Project = S['Project']
export function ProjectMenu({
  project,
  all,
  select,
}: {
  project?: Project
  all: Project[]
  select: (id: string) => void
}) {
  const client = useQueryClient()
  const root = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const rows = useRef<HTMLDivElement>(null)
  const archiveButton = useRef<HTMLButtonElement>(null)
  const cancelButton = useRef<HTMLButtonElement>(null)
  const [open, toggle] = useState(false)
  const [archive, view] = useState(!project)
  const [confirm, ask] = useState(false)
  const [busy, saving] = useState(false)
  const [error, fail] = useState('')
  const canArchive = !demo && all.every((p) => p.archive)
  const items = all.filter((p) => !!p.archive?.archived === archive)
  function showProjects() {
    view(!project)
    ask(false)
    toggle(true)
  }
  function focusRow(key: string) {
    const buttons = Array.from(rows.current?.querySelectorAll<HTMLButtonElement>('button:enabled') ?? [])
    if (!buttons.length) return
    const index = buttons.findIndex((button) => button === document.activeElement)
    const last = buttons.length - 1
    if (key === 'Home') buttons[0].focus()
    else if (key === 'End') buttons[last].focus()
    else if (index < 0) {
      const current = buttons.find((button) => button.getAttribute('aria-current') === 'true')
      const fallback = buttons[key === 'ArrowUp' ? last : 0]
      ;(current ?? fallback).focus()
    } else {
      const step = key === 'ArrowUp' ? -1 : 1
      buttons[(index + step + buttons.length) % buttons.length].focus()
    }
  }
  function close() {
    toggle(false)
    ask(false)
    trigger.current?.focus()
  }
  useEffect(() => {
    if (!open) return
    function outside(e: PointerEvent) {
      if (!root.current?.contains(e.target as Node)) toggle(false)
    }
    if (confirm) cancelButton.current?.focus()
    function escape(e: KeyboardEvent) {
      if (e.key === 'Escape') close()
    }
    document.addEventListener('keydown', escape)
    document.addEventListener('pointerdown', outside)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [open, confirm])
  async function change(p: Project, archived: boolean) {
    saving(true)
    fail('')
    try {
      await api.setProjectArchive(p, archived)
      const fresh = await api.projects()
      const saved = fresh.items.find((x) => x.projectId === p.projectId)
      if (saved?.archive?.archived !== archived)
        throw new Error('Состояние проекта изменилось. Обновите список.')
      await client.cancelQueries({ queryKey: ['projects'] })
      client.setQueryData(['projects'], fresh)
      if (!archived) select(p.projectId)
      close()
    } catch (e) {
      fail(e instanceof Error ? e.message : 'Не удалось обновить проект')
      await client.invalidateQueries({ queryKey: ['projects'] })
    } finally {
      saving(false)
    }
  }
  return (
    <div
      ref={root}
      className={s.projectMenu}
      onKeyDown={(e) => {
        if (confirm || busy) return
        const { key } = e
        if (key !== 'ArrowDown' && key !== 'ArrowUp' && !(open && (key === 'Home' || key === 'End')))
          return
        e.preventDefault()
        if (open) focusRow(key)
        else {
          showProjects()
          requestAnimationFrame(() => focusRow(key))
        }
      }}
      onBlur={(e) => {
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget as Node)) toggle(false)
      }}
    >
      <button
        type="button"
        ref={trigger}
        id="project-switcher"
        aria-label={'Проект · ' + (project?.name ?? 'Архив')}
        title={project?.name ?? 'Архив'}
        aria-expanded={open}
        onClick={open ? close : showProjects}
      >
        <Layers3 data-color="iris" />
        <span>{project?.name ?? 'Архив'}</span>
        <ChevronDown />
      </button>
      {open && (
        <div className={s.projectPopup} onPointerMove={reflectPointer} role="group" aria-label="Проекты">
          {confirm && project ? (
            <>
              <strong>Перенести «{project.name}» в архив?</strong>
              <p>
                Проект скроется в кабинете у всех пользователей. Задачи и история сохранятся. Выполнение
                задач продолжится.
              </p>
              <div className={s.end}>
                <button
                  ref={cancelButton}
                  disabled={busy}
                  onClick={() => {
                    ask(false)
                    requestAnimationFrame(() => archiveButton.current?.focus())
                  }}
                >
                  Отмена
                </button>
                <button className={s.primary} disabled={busy} onClick={() => change(project, true)}>
                  В архив
                </button>
              </div>
            </>
          ) : (
            <>
              {canArchive ? (
                <div className={s.between}>
                  <button
                    disabled={busy || !project}
                    aria-pressed={!archive}
                    onClick={() => view(false)}
                  >
                    Проекты
                  </button>
                  <button disabled={busy} aria-pressed={archive} onClick={() => view(true)}>
                    Архив · {all.filter((p) => p.archive?.archived).length}
                  </button>
                </div>
              ) : (
                <div className={s.projectHeading}>
                  Проекты <span>{items.length}</span>
                </div>
              )}
              <div ref={rows} className={s.projectRows}>
                {!items.length && <p>В архиве пока пусто</p>}
                {items.map((x) =>
                  archive ? (
                    <button
                      key={x.projectId}
                      disabled={busy}
                      aria-label={'Вернуть ' + x.name}
                      title="Вернуть из архива"
                      onClick={() => change(x, false)}
                    >
                      <span>{x.name}</span>
                      <ArchiveRestore />
                    </button>
                  ) : (
                    <button
                      key={x.projectId}
                      disabled={busy}
                      aria-current={x.projectId === project?.projectId}
                      onClick={() => {
                        close()
                        if (x.projectId !== project?.projectId) {
                          select(x.projectId)
                          // The workspace remounts when its project changes.
                          requestAnimationFrame(() =>
                            document.getElementById('project-switcher')?.focus(),
                          )
                        }
                      }}
                    >
                      {x.projectId === project?.projectId ? <FolderOpen /> : <Folder />}
                      <span>{x.name}</span>
                      {x.projectId === project?.projectId && <Check />}
                    </button>
                  ),
                )}
              </div>
              {canArchive && !archive && project && (
                <button ref={archiveButton} disabled={busy} onClick={() => ask(true)}>
                  <Archive />
                  Архивировать проект
                </button>
              )}
            </>
          )}
          {error && <p role="alert">{error}</p>}
        </div>
      )}
    </div>
  )
}
