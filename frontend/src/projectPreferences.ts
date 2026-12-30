import { useEffect, useState } from 'react'
import { mode, type S } from './types'

type Project = S['Project']
type Preferences = {
  home: string
  favorites: string[]
  order: string[]
  recent: Record<string, number>
  sort: 'manual' | 'recent'
}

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
    recent: Object.fromEntries(
      Object.entries(value.recent ?? {}).filter(
        ([, at]) => Number.isSafeInteger(at) && at > 0 && at < 8640000000000000,
      ),
    ),
    sort: value.sort === 'recent' ? 'recent' : 'manual',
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

export function useProjectPreferences() {
  const [prefs, set] = useState(read)
  const [temporary, warn] = useState(false)
  useEffect(() => {
    function sync(event: StorageEvent) {
      if (event.key === key || event.key === null) set(read())
    }
    window.addEventListener('storage', sync)
    return () => window.removeEventListener('storage', sync)
  }, [])

  function save(changes: Partial<Preferences>) {
    const next = { ...prefs, ...changes }
    set(next)
    try {
      localStorage.setItem(key, JSON.stringify(next))
      warn(false)
    } catch {
      warn(true)
    }
  }

  function visit(id: string) {
    if (id) save({ recent: { ...prefs.recent, [id]: Date.now() } })
  }

  return { prefs, temporary, save, visit }
}

export type ProjectPreferences = ReturnType<typeof useProjectPreferences>
