import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import {
  Archive,
  ArchiveRestore,
  ChevronDown,
  Clock3,
  House,
  Layers3,
  ListOrdered,
  Search,
  Star,
} from 'lucide-react'
import { ProjectRows } from './ProjectRows'
import { orderedProjects, type ProjectPreferences } from './projectPreferences'
import c from './projects.module.css'
import { api } from './api'
import { demo, type S } from './types'
import { reflectPointer } from './ui'
import s from './style.module.css'

type Project = S['Project']
export function ProjectMenu({
  project,
  all,
  select,
  preferences,
}: {
  project?: Project
  preferences: ProjectPreferences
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
  const [favorites, onlyFavorites] = useState(false)
  const [query, search] = useState('')
  const { prefs, save } = preferences
  const active = all.filter((p) => !p.archive?.archived)
  const starred = active.filter((p) => prefs.favorites.includes(p.projectId))
  const home = active.find((p) => p.projectId === prefs.home)
  const recent = prefs.sort === 'recent'
  const manual = orderedProjects(favorites ? starred : active, prefs.order)
  const list = archive
    ? all.filter((p) => p.archive?.archived)
    : recent
      ? manual.sort(
          (a, b) =>
            (Date.parse(b.lastActivityAt ?? '') || 0) - (Date.parse(a.lastActivityAt ?? '') || 0),
        )
      : manual
  const term = query.trim().toLowerCase()
  const items = list.filter(
    (p) => p.name.toLowerCase().includes(term) || p.projectId.toLowerCase().includes(term),
  )
  function tab(archived: boolean, starred = false) {
    view(archived)
    onlyFavorites(starred)
    search('')
  }
  function choose(id: string) {
    close()
    select(id)
    // The workspace remounts when its project changes.
    requestAnimationFrame(() => document.getElementById('project-switcher')?.focus())
  }
  function showProjects() {
    tab(!project)
    ask(false)
    toggle(true)
    if (preferences.server || demo) preferences.refresh()
  }
  function focusRow(key: string) {
    const buttons = Array.from(
      rows.current?.querySelectorAll<HTMLButtonElement>(
        'button[aria-current]:enabled, button[data-restore]:enabled',
      ) ?? [],
    )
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
    const timer = preferences.server ? window.setInterval(preferences.refresh, 10000) : undefined
    window.addEventListener('focus', preferences.refresh)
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
      window.clearInterval(timer)
      window.removeEventListener('focus', preferences.refresh)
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
      else if (!preferences.server && p.projectId === prefs.home) save({ home: '' })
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
        if (e.target instanceof HTMLInputElement && !['ArrowUp', 'ArrowDown'].includes(e.key)) return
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
              <div className={c.tabs}>
                <button
                  disabled={busy || !project}
                  aria-pressed={!archive && !favorites}
                  onClick={() => tab(false)}
                >
                  Проекты <span>{active.length}</span>
                </button>
                <button
                  disabled={busy || !project}
                  aria-pressed={favorites}
                  onClick={() => tab(false, true)}
                >
                  <Star size={13} />
                  Избранное <span>{starred.length}</span>
                </button>
                {canArchive && (
                  <button disabled={busy} aria-pressed={archive} onClick={() => tab(true)}>
                    Архив · {all.length - active.length}
                  </button>
                )}
              </div>
              {all.length > 5 && (
                <label className={c.search}>
                  <Search size={14} />
                  <input
                    type="search"
                    aria-label="Поиск проектов"
                    placeholder="Найти проект"
                    value={query}
                    onChange={(e) => search(e.target.value)}
                  />
                </label>
              )}
              {!archive && active.length > 1 && (
                <div className={c.sort}>
                  <button
                    disabled={preferences.busy}
                    aria-pressed={!recent}
                    onClick={() => save({ sort: 'manual' })}
                  >
                    <ListOrdered size={14} />
                    Мой порядок
                  </button>
                  <button
                    disabled={preferences.busy}
                    aria-pressed={recent}
                    title="По последнему изменению задач, включая работу исполнителей"
                    onClick={() => save({ sort: 'recent' })}
                  >
                    <Clock3 size={14} />
                    Недавние
                  </button>
                </div>
              )}
              <div ref={rows} className={s.projectRows}>
                {!items.length ? (
                  <p>
                    {term
                      ? 'Проект не найден'
                      : archive
                        ? 'В архиве пока пусто'
                        : 'Нажмите звезду рядом с проектом, чтобы добавить его в избранное.'}
                  </p>
                ) : archive ? (
                  items.map((x) => (
                    <button
                      key={x.projectId}
                      data-restore
                      disabled={busy}
                      aria-label={'Вернуть ' + x.name}
                      title="Вернуть из архива"
                      onClick={() => change(x, false)}
                    >
                      <span>{x.name}</span>
                      <ArchiveRestore />
                    </button>
                  ))
                ) : (
                  <ProjectRows
                    key={String(favorites) + prefs.sort + term}
                    items={items}
                    current={project?.projectId}
                    manual={!favorites && !recent && !term}
                    choose={choose}
                    preferences={preferences}
                  />
                )}
              </div>
              {!archive && (
                <div className={c.defaultNote}>
                  <House size={13} />
                  {home ? (
                    <>
                      При входе <strong title={home.name}>{home.name}</strong>
                    </>
                  ) : (
                    'Выберите проект для входа'
                  )}
                </div>
              )}
              {preferences.migrate && (
                <button disabled={preferences.busy} onClick={preferences.migrate}>
                  Перенести настройки этого браузера на сервер
                </button>
              )}
              {preferences.error && <p role="alert">{preferences.error}</p>}
              {preferences.localOnly && (
                <p role="status">Эта версия сервера сохраняет настройки только в браузере.</p>
              )}
              {canArchive && !archive && project && (
                <button
                  ref={archiveButton}
                  disabled={busy || preferences.busy}
                  onClick={() => ask(true)}
                >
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
