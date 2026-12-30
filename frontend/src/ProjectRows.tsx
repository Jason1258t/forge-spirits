import { useEffect, useRef, useState, type PointerEvent } from 'react'
import { Check, Folder, FolderOpen, GripVertical, House, Star } from 'lucide-react'
import type { S } from './types'
import { moveProject, type ProjectPreferences } from './projectPreferences'
import c from './projects.module.css'

type Project = S['Project']
type Drag = { from: number; to: number; offset: number }

function targetAt(container: HTMLDivElement, y: number) {
  const localY = y - container.getBoundingClientRect().top + container.scrollTop
  const rows = Array.from(container.children) as HTMLElement[]
  const index = rows.findIndex((row) => row.offsetTop + row.offsetHeight > localY)
  return index < 0 ? rows.length - 1 : index
}

function visitTime(ms: number) {
  const at = new Date(ms)
  return at.toDateString() === new Date().toDateString()
    ? at.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' })
    : at.toLocaleDateString('ru-RU', { day: 'numeric', month: 'short' })
}

export function ProjectRows({
  items,
  current,
  choose,
  preferences: { prefs, save, busy, gesture },
  manual,
}: {
  items: Project[]
  current?: string
  choose: (id: string) => void
  preferences: ProjectPreferences
  manual: boolean
}) {
  const list = useRef<HTMLDivElement>(null)
  const [drag, setDrag] = useState<Drag>()
  const [message, announce] = useState('')
  const handle = useRef<HTMLButtonElement | null>(null)
  const pointer = useRef({ id: -1, start: 0, y: 0, scroll: 0, min: 0, max: 0 })

  function move(from: number, to: number) {
    if (from === to || to < 0 || to >= items.length) return
    save({ order: moveProject(items, from, to) })
    announce(items[from].name + ' · позиция ' + (to + 1) + ' из ' + items.length)
    requestAnimationFrame(() => list.current?.children[to]?.scrollIntoView({ block: 'nearest' }))
  }

  function start(e: PointerEvent<HTMLButtonElement>, index: number) {
    if (!e.isPrimary || e.button !== 0 || !list.current) return
    gesture(true)
    handle.current = e.currentTarget
    e.currentTarget.setPointerCapture(e.pointerId)
    // Keep the translated row within the original list, even when the pointer leaves it.
    const row = list.current.children[index] as HTMLElement
    pointer.current = {
      id: e.pointerId,
      start: e.clientY,
      y: e.clientY,
      scroll: list.current.scrollTop,
      min: -row.offsetTop,
      max: list.current.scrollHeight - row.offsetHeight - row.offsetTop,
    }
    setDrag({ from: index, to: index, offset: 0 })
  }

  const from = drag?.from
  useEffect(() => {
    const container = list.current
    if (from === undefined || !container) return
    let frame = 0
    function update() {
      if (!container) return
      const { y, start, scroll, min, max } = pointer.current
      const box = container.getBoundingClientRect()
      const edge = 28
      if (Math.abs(y - start) > 4) {
        if (y < box.top + edge) container.scrollTop -= 6
        if (y > box.bottom - edge) container.scrollTop += 6
      }
      // Layout positions stay fixed while the dragged row follows the pointer.
      const offset = Math.max(min, Math.min(max, y - start + container.scrollTop - scroll))
      const to = targetAt(container, y)
      setDrag((d) => (d && (d.to !== to || d.offset !== offset) ? { ...d, to, offset } : d))
      frame = requestAnimationFrame(update)
    }
    function cancel(e: KeyboardEvent) {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      handle.current?.releasePointerCapture(pointer.current.id)
      setDrag(undefined)
    }
    frame = requestAnimationFrame(update)
    window.addEventListener('keydown', cancel, true)
    return () => {
      gesture(false)
      cancelAnimationFrame(frame)
      window.removeEventListener('keydown', cancel, true)
    }
  }, [from])

  return (
    <>
      <div ref={list} className={c.list}>
        {items.map(({ name, projectId: id, lastActivityAt }, index) => {
          const visited = lastActivityAt ? Date.parse(lastActivityAt) || undefined : undefined
          const favorite = prefs.favorites.includes(id)
          const home = prefs.home === id
          const selected = id === current
          const moving = drag?.from === index
          const target = drag && drag.to === index && !moving
          const starLabel = (favorite ? 'Убрать из избранного' : 'В избранное') + ' · ' + name
          const homeLabel =
            (home ? 'Снять выбор по умолчанию' : 'Сделать проектом по умолчанию') + ' · ' + name
          return (
            <div
              key={id}
              className={c.row}
              data-selected={selected}
              data-dragging={moving}
              data-insert={target ? (drag.from < index ? 'after' : 'before') : undefined}
              style={moving ? { translate: '0 ' + drag.offset + 'px' } : undefined}
            >
              {manual && items.length > 1 && (
                <button
                  type="button"
                  disabled={busy}
                  className={c.handle}
                  aria-label={'Переместить · ' + name}
                  title="Перетащите или используйте ↑ и ↓"
                  aria-keyshortcuts="ArrowUp ArrowDown"
                  onPointerDown={(e) => start(e, index)}
                  onPointerMove={(e) => {
                    if (e.pointerId !== pointer.current.id || !list.current) return
                    pointer.current.y = e.clientY
                    // A quick drag can end before the next animation frame.
                    const to = targetAt(list.current, e.clientY)
                    setDrag((d) => (d && d.to !== to ? { ...d, to } : d))
                  }}
                  onPointerUp={(e) => {
                    if (e.pointerId !== pointer.current.id || !drag) return
                    // The last rendered line is authoritative. Capture can deliver pointerup
                    // at the original handle, even after the pointer has crossed several rows.
                    if (drag.from === index) move(drag.from, drag.to)
                    setDrag(undefined)
                  }}
                  onPointerCancel={() => setDrag(undefined)}
                  onLostPointerCapture={() => setDrag(undefined)}
                  onKeyDown={(e) => {
                    if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
                    e.preventDefault()
                    e.stopPropagation()
                    move(index, index + (e.key === 'ArrowUp' ? -1 : 1))
                  }}
                >
                  <GripVertical size={14} />
                </button>
              )}
              <button
                type="button"
                className={c.name}
                aria-current={selected}
                onClick={() => choose(id)}
              >
                {selected ? <FolderOpen /> : <Folder />}
                <span>{name}</span>
                {prefs.sort === 'recent' && visited && (
                  <time
                    aria-hidden="true"
                    dateTime={new Date(visited).toISOString()}
                    title={new Date(visited).toLocaleString('ru-RU')}
                  >
                    {visitTime(visited)}
                  </time>
                )}
                {selected && <Check size={14} />}
              </button>
              <button
                type="button"
                disabled={busy}
                className={c.star}
                aria-pressed={favorite}
                title={starLabel}
                aria-label={starLabel}
                onClick={() =>
                  save({
                    favorites: favorite
                      ? prefs.favorites.filter((x) => x !== id)
                      : [...prefs.favorites, id],
                  })
                }
              >
                <Star fill={favorite ? 'currentColor' : 'none'} />
              </button>
              <button
                type="button"
                disabled={busy}
                className={c.home}
                aria-pressed={home}
                title={homeLabel}
                aria-label={homeLabel}
                onClick={() => {
                  save({ home: home ? '' : id })
                  announce(home ? 'Проект по умолчанию не выбран' : 'При входе откроется ' + name)
                }}
              >
                <House />
              </button>
            </div>
          )
        })}
      </div>
      <span role="status" className={c.announcement}>
        {message}
      </span>
    </>
  )
}
