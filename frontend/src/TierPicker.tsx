import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from './api'
import { tierLabel, tierNames } from './matrix'
import type { Connection } from './library'
import { ErrorBox } from './ui'
import type { S } from './types'
import c from './library.module.css'

export function TierPicker({ item }: { item: Connection }) {
  const qc = useQueryClient()
  const change = useMutation({
    mutationFn: (tier: S['TierChange']['tier']) => api.setTier(item, tier),
    onSettled: async () => {
      await Promise.all(
        ['model-matrix', 'connections'].map((key) => qc.invalidateQueries({ queryKey: [key] })),
      )
    },
  })
  return (
    <>
      <select
        className={c.tier}
        aria-label={'Тир · ' + item.model}
        value={item.tier ?? ''}
        disabled={change.isPending}
        onChange={(e) => change.mutate(e.target.value as S['TierChange']['tier'])}
      >
        <option value="">Без тира</option>
        {Object.keys(tierNames).map((key) => {
          const t = key as S['ModelTier']
          return (
            <option value={t} key={t} title={tierNames[t]}>
              {tierLabel(t)}
            </option>
          )
        })}
      </select>
      {change.error && <ErrorBox error={change.error} />}
    </>
  )
}
