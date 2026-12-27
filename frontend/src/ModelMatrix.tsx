import { TestResult, ModelDetails, WireStats } from './Gateways'
import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Check, FlaskConical, Minus, RefreshCw, Search, Table2 } from 'lucide-react'
import { api } from './api'
import { harnessName, harnessNames, providerNames, type Connection } from './library'
import { HarnessSelect, ModuleError, useCatalogProbe } from './libraryUi'
import { catalogStates, inferenceReasons, inferenceStates, routeView, type ModelEntry } from './matrix'
import { demo, Problem } from './types'
import { ErrorBox, Loading, Select } from './ui'
import s from './style.module.css'
import c from './library.module.css'

function Probe({ item, detail }: { item?: Connection; detail: string }) {
  const test = useCatalogProbe(item)
  if (!item) return <small>Для проверки обновите данные подключения.</small>
  return (
    <>
      <button disabled={test.busy} className={s.outline} onClick={() => test.mutate()}>
        <FlaskConical />
        {test.busy ? 'Проверка…' : 'Проверить каталог'}
      </button>
      {test.error && (
        <ErrorBox
          error={
            test.error instanceof Problem && test.error.code === 'revision_conflict'
              ? new Error('Подключение изменилось. Обновите матрицу.')
              : test.error
          }
        />
      )}
      {test.data && (
        <small role="status">
          {test.data.ok ? 'Проверка пройдена' : 'Проверка не пройдена'} · {test.data.latencyMs} мс
          {!test.data.ok && detail !== test.data.detail && ' · ' + test.data.detail}
        </small>
      )}
    </>
  )
}

const when = new Intl.DateTimeFormat('ru-RU', { dateStyle: 'short', timeStyle: 'medium' })

function LocalTime({ value }: { value: string }) {
  return (
    <time dateTime={value} title={value}>
      {when.format(new Date(value))}
    </time>
  )
}

function Calls({ calls }: Pick<ReturnType<typeof routeView>, 'calls'>) {
  if (!calls.length) return <span data-color="muted">Нет наблюдений</span>
  return calls.map((call) => {
    const [label, color] = inferenceStates[call.status]
    return (
      <div key={call.harness} className={c.call}>
        <div>
          <b>{harnessName(call.harness)}</b> <strong data-color={color}>{label}</strong>
        </div>
        <LocalTime value={call.observedAt} />
        <WireStats stats={call.stats} />
        {call.reason && <p>{inferenceReasons[call.reason]}</p>}
        {call.status === 'unknown' && (
          <p>Перед повтором сверьте сессию, изменения файлов и внешние действия инструментов.</p>
        )}
        {call.retryAfter && (
          <div className={c.retry} data-color={call.excluded ? 'orange' : 'muted'}>
            {call.excluded ? 'Исключён до' : 'Срок исключения истёк'}{' '}
            <LocalTime value={call.retryAfter} />
          </div>
        )}
      </div>
    )
  })
}

// Expire a displayed exclusion locally without polling or retrying a model call.
function useExclusionClock(rows: ModelEntry[]) {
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

function Catalog({ row }: { row: ModelEntry }) {
  const [label, color] = catalogStates[row.status]
  return (
    <>
      <strong data-color={color}>{label}</strong>
      {row.observedAt ? <LocalTime value={row.observedAt} /> : <small>Нет времени проверки</small>}
      {row.detail && <p>{row.detail}</p>}
    </>
  )
}

export function ModelMatrix() {
  const matrix = useQuery({ queryKey: ['model-matrix'], queryFn: api.getModelMatrix, gcTime: 0 })
  const library = useQuery({ queryKey: ['connections'], queryFn: api.connections })
  const [text, search] = useState('')
  const [cli, choose] = useState('')
  const [status, filter] = useState('')
  const [outcome, setOutcome] = useState('')
  const rows = matrix.data ?? []
  const now = useExclusionClock(rows)
  const harnesses = Array.from(
    new Set([...Object.keys(harnessNames), ...rows.flatMap((row) => row.harnesses)]),
  )
  const byId = new Map((library.error ? [] : (library.data ?? [])).map((item) => [item.id, item]))
  const [collapsed, collapse] = useState<string[]>([])
  const pools = providerNames([...byId.values()])
  const [gateway, selectGateway] = useState('')
  const visible = rows
    .filter(
      (row) =>
        (!gateway || byId.get(row.connectionId)?.gatewayId === gateway) &&
        (!cli || row.harnesses.includes(cli)) &&
        (!status || row.status === status) &&
        [
          row.connectionId,
          row.model,
          byId.get(row.connectionId)?.name ?? '',
          byId.get(row.connectionId)?.info?.owner ?? '',
        ].some((value) => value.toLowerCase().includes(text.trim().toLowerCase())),
    )
    .map((row) => routeView(row, cli, now))
    .filter((view) => !outcome || (outcome === 'success' ? view.successful : view.excluded))
    .sort((a, b) => a.priority - b.priority || b.lastSuccess - a.lastSuccess)
  const groups = new Map<string, typeof visible>()
  for (const view of visible) {
    const key = byId.get(view.row.connectionId)?.gatewayId ?? ''
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(view)
  }
  function refresh() {
    void matrix.refetch()
    void library.refetch()
  }
  return (
    <>
      <div className={c.heading}>
        <div>
          <h1>Матрица моделей</h1>
          <p>
            {demo && 'Демо. '}Наличие модели в каталоге не подтверждает генерацию или доступную квоту.
          </p>
        </div>
        <button
          className={s.outline}
          disabled={matrix.isFetching || library.isFetching}
          onClick={refresh}
        >
          <RefreshCw />
          Обновить матрицу
        </button>
      </div>
      <div className={`${c.filters} ${c.matrixFilters}`}>
        <label className={s.search}>
          <Search />
          <input
            type="search"
            aria-label="Поиск моделей"
            placeholder="Модель, провайдер или ID"
            value={text}
            onChange={(e) => {
              search(e.target.value)
              collapse([])
            }}
          />
        </label>
        <HarnessSelect value={cli} change={choose} options={harnesses} />
        {(pools.size > 0 || gateway) && (
          <Select
            label="Шлюз исполнителя"
            value={gateway}
            onChange={(id) => {
              selectGateway(id)
              collapse([])
            }}
            content={gateway ? (pools.get(gateway) ?? 'Шлюз недоступен') : 'Все шлюзы'}
          >
            <option value="">Все шлюзы</option>
            {[...pools].map(([id, name]) => (
              <option key={id} value={id}>
                {name}
              </option>
            ))}
          </Select>
        )}
        <Select
          label="Состояние каталога"
          value={status}
          onChange={filter}
          content={status ? catalogStates[status as ModelEntry['status']][0] : 'Все состояния'}
        >
          <option value="">Все состояния</option>
          {Object.entries(catalogStates).map(([v, [label]]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </Select>
        <Select
          label="Вызовы модели"
          value={outcome}
          onChange={setOutcome}
          content={
            outcome === 'success' ? 'С успехом' : outcome === 'excluded' ? 'Исключены' : 'Все вызовы'
          }
        >
          <option value="">Все вызовы</option>
          <option value="success">С успехом</option>
          <option value="excluded">Исключены</option>
        </Select>
      </div>
      {matrix.error ? (
        <ModuleError error={matrix.error} retry={refresh} />
      ) : matrix.isPending ? (
        <Loading />
      ) : !visible.length ? (
        <div className={c.empty}>
          <Table2 />
          <h2>{rows.length ? 'Нет совпадений' : 'Моделей пока нет'}</h2>
          {rows.length ? (
            <button
              className={s.outline}
              onClick={() => {
                search('')
                choose('')
                selectGateway('')
                filter('')
                setOutcome('')
              }}
            >
              Сбросить фильтры
            </button>
          ) : (
            <p>Добавьте подключение в библиотеке.</p>
          )}
        </div>
      ) : (
        <>
          <p className={c.legend}>
            В каждой группе сначала идут подключения с успешным вызовом выбранного CLI, от новых к
            старым. Исключённые и выключенные — в конце. Сортировка не меняет маршруты. Время местное.
            Последний вызов относится к подключению и CLI без привязки к задаче.
          </p>
          {library.error && <ErrorBox error={library.error} retry={library.refetch} />}
          <div className={c.matrix}>
            <table aria-label="Матрица моделей">
              <thead>
                <tr>
                  <th scope="col">Модель и подключение</th>
                  <th scope="col">Совместимость</th>
                  <th scope="col">Каталог и время проверки</th>
                  <th scope="col">Последний вызов модели по CLI</th>
                </tr>
              </thead>
              {[...groups].map(([group, entries]) => {
                const first = byId.get(entries[0].row.connectionId)
                const hidden = collapsed.includes(group)
                return (
                  <tbody key={group} className={group ? c.grouped : undefined}>
                    {group && (
                      <tr className={c.groupTitle}>
                        <th colSpan={4} scope="rowgroup">
                          <button
                            aria-expanded={!hidden}
                            onClick={() => {
                              collapse(
                                hidden ? collapsed.filter((x) => x !== group) : [...collapsed, group],
                              )
                            }}
                          >
                            {hidden ? '▸' : '▾'} {first?.name} · {entries.length} · {first?.baseUrl}
                          </button>
                        </th>
                      </tr>
                    )}
                    {!hidden &&
                      entries.map(({ row, calls }) => {
                        const found = byId.get(row.connectionId)
                        const item = found?.model === row.model ? found : undefined
                        return (
                          <tr key={JSON.stringify([row.connectionId, row.model])}>
                            <th scope="row">
                              {item?.gatewayId ? (
                                <>
                                  <ModelDetails item={item} />
                                  <small>
                                    Контекст / выход · {item.info?.contextTokens ?? '—'} /{' '}
                                    {item.info?.outputTokens ?? '—'}
                                  </small>
                                </>
                              ) : (
                                <>
                                  {row.model}
                                  <code>{row.connectionId}</code>
                                </>
                              )}
                              <small>
                                {row.enabled ? 'Подключение включено' : 'Подключение выключено'}
                              </small>
                            </th>
                            <td className={c.compatible}>
                              <span className={c.mobileTitle}>Совместимость</span>
                              <div>
                                {(group ? row.harnesses : harnesses).map((h) => {
                                  const supported = row.harnesses.includes(h)
                                  const Icon = supported ? Check : Minus
                                  return (
                                    <span key={h} data-selected={h === cli}>
                                      <span>{harnessName(h)}</span>
                                      <Icon
                                        role="img"
                                        aria-label={supported ? 'Совместимо' : 'Несовместимо'}
                                        data-color={supported ? 'green' : 'muted'}
                                      />
                                    </span>
                                  )
                                })}
                              </div>
                            </td>
                            <td className={c.catalog}>
                              <span className={c.mobileTitle}>Каталог и время проверки</span>
                              {group ? (
                                <>
                                  <strong title={row.detail} data-color={catalogStates[row.status][1]}>
                                    {catalogStates[row.status][0]}
                                  </strong>
                                  {row.observedAt && <LocalTime value={row.observedAt} />}
                                  <small>Тест генерации</small>
                                  <TestResult value={row.diagnostic} />
                                </>
                              ) : (
                                <>
                                  <Catalog row={row} />
                                  <div className={c.probe}>
                                    {library.isPending ? (
                                      <Loading />
                                    ) : (
                                      <Probe key={item?.revision} item={item} detail={row.detail} />
                                    )}
                                  </div>
                                </>
                              )}
                            </td>
                            <td className={c.inference}>
                              <span className={c.mobileTitle}>Последний вызов модели по CLI</span>
                              <Calls calls={calls} />
                            </td>
                          </tr>
                        )
                      })}
                  </tbody>
                )
              })}
            </table>
          </div>
        </>
      )}
    </>
  )
}
