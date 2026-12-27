import { useState, useEffect } from 'react'
import { sortModes, type ModelOrder, type ModelEntry } from './matrix'
import { useIsMutating, useMutation, useQueryClient } from '@tanstack/react-query'
import { Network, RefreshCw, Unplug } from 'lucide-react'
import { api } from './api'
import { harnessName, type Connection } from './library'
import { Problem } from './types'
import { ErrorBox, Select } from './ui'
import s from './style.module.css'
import c from './library.module.css'

export function useCatalogProbe(item?: Connection) {
  const qc = useQueryClient()
  const mutationKey = ['catalog-probe', item?.id]
  const busy = useIsMutating({ mutationKey }) > 0
  const probe = useMutation({
    mutationKey,
    mutationFn: () => {
      if (!item) throw new Error('Обновите подключение перед проверкой.')
      return api.probe(item)
    },
    onSettled: async () => {
      // A user may open the matrix while a test started in the library is still running.
      // Discard any older in-flight read before requesting the new observation.
      const matrix = { queryKey: ['model-matrix'] }
      await qc.cancelQueries(matrix)
      await qc.invalidateQueries(matrix)
    },
  })
  return { ...probe, busy }
}

export function ModuleError({ error, retry }: { error: Error; retry: () => void }) {
  const unavailable =
    error instanceof Problem &&
    ([404, 503].includes(error.status ?? 0) || ['not_found', 'unavailable'].includes(error.code))
  return unavailable ? (
    <section className={c.empty} role="alert">
      <Unplug />
      <h2>Модуль недоступен</h2>
      <p>Проверьте настройку модуля на Backend и повторите запрос.</p>
      <button className={s.outline} onClick={retry}>
        <RefreshCw />
        Обновить
      </button>
    </section>
  ) : (
    <ErrorBox error={error} retry={retry} />
  )
}
export function HarnessSelect({
  value,
  change,
  options,
}: {
  value: string
  change: (v: string) => void
  options: string[]
}) {
  return (
    <Select
      value={value}
      label="Фильтр по harness"
      content={
        <>
          <Network />
          {value ? harnessName(value) : 'Все harness'}
        </>
      }
      onChange={change}
    >
      <option value="">Все harness</option>
      {options.map((id) => (
        <option key={id} value={id}>
          {harnessName(id)}
        </option>
      ))}
    </Select>
  )
}

export function ModelSort({
  order,
  change,
}: {
  order: ModelOrder
  change: (order: ModelOrder) => void
}) {
  return (
    <Select
      label="Сортировка моделей"
      value={order}
      onChange={(v) => change(v as ModelOrder)}
      content={sortModes[order]}
    >
      {Object.entries(sortModes).map(([v, label]) => (
        <option key={v} value={v}>
          {label}
        </option>
      ))}
    </Select>
  )
}

// Expire a displayed exclusion locally without polling or retrying a model call.
export function useExclusionClock(rows: ModelEntry[]) {
  const [, tick] = useState(0)
  const now = Date.now()
  let next = Infinity
  for (const row of rows) {
    for (const call of row.inference ?? []) {
      if (!call.retryAfter) continue
      const end = Date.parse(call.retryAfter)
      if (end > now) next = Math.min(next, end)
    }
  }
  useEffect(() => {
    if (!Number.isFinite(next)) return
    const timer = setTimeout(() => tick((n) => n + 1), Math.min(next - Date.now(), 2_147_483_647))
    return () => clearTimeout(timer)
  }, [next, now])
  return now
}
