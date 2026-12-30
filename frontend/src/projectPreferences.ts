import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, connect, send } from './api'
import { demo, mode, Problem, type S } from './types'

type Project = S['Project']
type Preferences = S['ProjectPreferencesInput']
type Page = S['ProjectPage']
const key = 'forge:projects:v1:' + mode

function read(): Preferences {
  let value: Partial<Preferences> = {}
  try {
    value = JSON.parse(localStorage.getItem(key) ?? '{}') ?? {}
  } catch {
    // A damaged or disabled preferences store must not block the workspace.
  }
  const ids = (v: unknown) =>
    Array.isArray(v) ? Array.from(new Set(v.filter((x): x is string => typeof x === 'string'))) : []
  return {
    home: typeof value.home === 'string' ? value.home : '',
    favorites: ids(value.favorites),
    order: ids(value.order),
    sort: value.sort === 'recent' ? 'recent' : 'manual',
  }
}

function fromPage({ items, projectSort }: Page): Preferences {
  return {
    home: items.find((p) => p.isDefault && !p.archive?.archived)?.projectId ?? '',
    favorites: items.filter((p) => p.favorite).map((p) => p.projectId),
    order: items
      .filter((p) => p.position !== undefined)
      .sort((a, b) => a.position! - b.position!)
      .map((p) => p.projectId),
    sort: projectSort ?? 'manual',
  }
}

export function orderedProjects(projects: Project[], order: string[]) {
  const ranks = new Map(order.map((id, i) => [id, i]))
  const rank = (project: Project) => ranks.get(project.projectId) ?? ranks.size
  return [...projects].sort((a, b) => rank(a) - rank(b))
}

export function moveProject(projects: Project[], from: number, to: number) {
  const order = projects.map((p) => p.projectId)
  const [id] = order.splice(from, 1)
  order.splice(to, 0, id)
  return order
}

// A lost PUT response is safe to reconcile from the next revision. Never repeat the write.
async function persist(body: Preferences, revision: string) {
  const transport = await connect()
  const expected = String(BigInt(revision) + 1n)
  return send<Page>(
    '/project-preferences',
    { method: 'PUT', body, revision },
    {
      ...transport,
      async request(path, write, key) {
        try {
          const receipt = (await transport.request(path, write, key)) as S['ProjectPreferencesRevision']
          if (receipt?.revision !== expected) throw Error('Нет подтверждения записи')
        } catch (e) {
          if (e instanceof Problem && e.code !== 'outcome_unknown') throw e
        }
        const fresh = await api.projects()
        const current = fromPage(fresh)
        if (
          fresh.preferenceRevision !== expected ||
          current.sort !== body.sort ||
          current.home !== body.home ||
          current.order.join('/') !== body.order.join('/') ||
          current.favorites.slice().sort().join('/') !== body.favorites.slice().sort().join('/')
        ) {
          if (fresh.preferenceRevision && BigInt(fresh.preferenceRevision) > BigInt(revision))
            throw new Problem('revision_conflict', 'Настройки изменились')
          throw Error('Нет подтверждения записи')
        }
        return fresh
      },
    },
  )
}

export function useProjectPreferences(page: Page) {
  const client = useQueryClient()
  const [local, setLocal] = useState(read)
  const [pending, setPending] = useState<Preferences>()
  const [error, warn] = useState('')
  const revision = page.preferenceRevision
  const prefs = pending ?? (revision ? fromPage(page) : local)
  const saving = useRef(false)
  const dragging = useRef(false)
  const refresh = () => {
    if (!dragging.current && !saving.current) void client.invalidateQueries({ queryKey: ['projects'] })
  }
  useEffect(() => {
    function sync(event: StorageEvent) {
      if (!revision && (event.key === key || event.key === null)) setLocal(read())
    }
    window.addEventListener('storage', sync)
    return () => window.removeEventListener('storage', sync)
  }, [revision])

  async function save(changes: Partial<Preferences>) {
    if (saving.current) return
    const next = { ...prefs, ...changes }
    warn('')
    if (!revision) {
      setLocal(next)
      try {
        localStorage.setItem(key, JSON.stringify(next))
      } catch {
        warn('Браузер не сохранил настройки. Они действуют до перезагрузки.')
      }
      return
    }
    saving.current = true
    setPending(next)
    try {
      await client.cancelQueries({ queryKey: ['projects'] })
      const fresh = await persist(next, revision)
      client.setQueryData(['projects'], fresh)
    } catch (e) {
      warn(
        e instanceof Problem && e.code === 'revision_conflict'
          ? 'Настройки изменились на другом устройстве. Проверьте список и повторите действие.'
          : 'Не удалось подтвердить сохранение. Проверьте соединение и список проектов.',
      )
      await client.invalidateQueries({ queryKey: ['projects'] })
    } finally {
      saving.current = false
      setPending(undefined)
    }
  }

  // Never publish the local settings of an arbitrary device on first contact.
  const allowed = new Set(page.items.filter((p) => !p.archive?.archived).map((p) => p.projectId))
  const previous = {
    home: allowed.has(local.home) ? local.home : '',
    order: local.order.filter((id) => allowed.has(id)),
    favorites: local.favorites.filter((id) => allowed.has(id)),
    sort: local.sort,
  }
  const migrate =
    revision &&
    prefs.sort === 'manual' &&
    !prefs.home &&
    !prefs.order.length &&
    !prefs.favorites.length &&
    (previous.home || previous.order.length || previous.favorites.length || previous.sort === 'recent')
      ? () => save(previous)
      : undefined
  function gesture(active: boolean) {
    dragging.current = active
    if (active) void client.cancelQueries({ queryKey: ['projects'] })
  }
  return {
    prefs,
    save,
    gesture,
    error,
    migrate,
    refresh,
    busy: !!pending,
    server: !!revision,
    localOnly: !demo && !revision,
  }
}
export type ProjectPreferences = ReturnType<typeof useProjectPreferences>
