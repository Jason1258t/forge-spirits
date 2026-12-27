import { TierPicker } from './TierPicker'
import { TestResult, ModelDetails, WireStats } from './Gateways'
import { Fragment, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Check, FlaskConical, Minus, RefreshCw, Search, Table2 } from 'lucide-react'
import { api } from './api'
import { harnessName, harnessNames, providerNames, type Connection } from './library'
import { HarnessSelect, ModuleError, useCatalogProbe, ModelSort, useExclusionClock } from './libraryUi'
import {
  availability,
  compareModels,
  isMetric,
  latestMetric,
  type Metric,
  type ModelOrder,
  tierNames,
  tierLabel,
  catalogLabel,
  catalogStates,
  inferenceReasons,
  inferenceStates,
  routeView,
  type ModelEntry,
} from './matrix'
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

function Calls({ view, metric }: { view: ReturnType<typeof routeView>; metric?: Metric }) {
  const { calls } = view
  const selected = metric && latestMetric(view, metric)
  if (!calls.length) return <span data-color="muted">Нет наблюдений</span>
  return calls.map((call) => {
    const [label, color] = inferenceStates[call.status]
    return (
      <div key={call.harness} className={c.call}>
        <div>
          <b>{harnessName(call.harness)}</b> <strong data-color={color}>{label}</strong>
        </div>
        <LocalTime value={call.observedAt} />
        <WireStats
          stats={call.stats}
          metric={metric}
          selected={!!selected && metric !== undefined && call.stats?.speed?.[metric] === selected}
        />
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

function Catalog({ row }: { row: ModelEntry }) {
  const [, color] = catalogStates[row.status]
  return (
    <>
      <strong data-color={color}>{catalogLabel(row)}</strong>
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
  const [order, sort] = useState<ModelOrder>('tier')
  const [tier, selectTier] = useState('')
  const [onlyReady, setReady] = useState(false)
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
  const [routeId, selectRoute] = useState('')
  const routes = useQuery({ queryKey: ['routes'], queryFn: api.routes, enabled: pools.size > 0 })
  const scope = routes.data?.find((r) => r.id === routeId)
  const combined = !!scope?.gateways && scope.gateways.length > 1 && !gateway
  const manualGateway =
    scope?.delegate && !scope.gateways ? byId.get(scope.connections[0])?.gatewayId : undefined
  const matched = rows
    .filter(
      (row) =>
        (!routeId ||
          (scope?.gateways?.includes(byId.get(row.connectionId)?.gatewayId ?? '') ??
            (manualGateway
              ? byId.get(row.connectionId)?.gatewayId === manualGateway
              : scope?.connections.includes(row.connectionId)))) &&
        (!tier || (row.tier ?? 'none') === tier) &&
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
  const counts = new Map<string, number>()
  for (const view of matched) {
    const id = combined ? routeId : byId.get(view.row.connectionId)?.gatewayId
    if (id) counts.set(id, (counts.get(id) ?? 0) + 1)
  }
  const visible = matched.filter((view) => !onlyReady || availability(view) === 0)
  const across = isMetric(order) && !combined && !gateway
  const groups = new Map<string, typeof visible>()
  for (const view of visible) {
    const key = across ? '' : combined ? routeId : (byId.get(view.row.connectionId)?.gatewayId ?? '')
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(view)
  }
  for (const entries of groups.values()) entries.sort((a, b) => compareModels(a, b, order))
  function refresh() {
    void matrix.refetch()
    void library.refetch()
    if (pools.size) void routes.refetch()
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
        <ModelSort order={order} change={sort} />
        {pools.size > 0 && (
          <Select
            label="Фильтр по тиру"
            value={tier}
            onChange={(v) => {
              selectTier(v)
              collapse([])
            }}
            content={
              tier ? tierLabel(tier === 'none' ? undefined : (tier as ModelEntry['tier'])) : 'Все тиры'
            }
          >
            <option value="">Все тиры</option>
            {Object.keys(tierNames).map((t) => (
              <option key={t} value={t}>
                {tierLabel(t as ModelEntry['tier'])}
              </option>
            ))}
            <option value="none">Без тира</option>
          </Select>
        )}
        {!!routes.data?.length && (
          <Select
            label="Маршрут матрицы"
            value={routeId}
            onChange={(id) => {
              selectRoute(id)
              choose(routes.data?.find((r) => r.id === id)?.harness ?? '')
              selectGateway('')
              collapse([])
            }}
            content={scope?.id ?? 'Все маршруты'}
          >
            <option value="">Все маршруты</option>
            {routes.data.map((r) => (
              <option key={r.id} value={r.id}>
                {r.id}
              </option>
            ))}
          </Select>
        )}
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
        {pools.size > 0 && (
          <button
            className={s.outline}
            aria-pressed={onlyReady}
            onClick={() => {
              setReady(!onlyReady)
              collapse([])
            }}
          >
            <Check />
            Только с ответом
          </button>
        )}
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
                selectRoute('')
                filter('')
                setOutcome('')
                selectTier('')
                setReady(false)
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
          {isMetric(order) && (
            <p className={c.legend}>
              Сравниваем медианы успешных рабочих вызовов. Без фильтра CLI выделен последний измеренный
              CLI для каждой модели. Сначала идут модели с замерами. Скорость в токенах оценочная. Объём
              ответа и нагрузка влияют на результат.
            </p>
          )}
          <p className={c.legend}>
            {order === 'tier'
              ? 'Внутри каждого тира сначала идут доступные модели. '
              : order === 'availability'
                ? 'Сначала идут доступные модели независимо от тира. '
                : ''}
            Доступность определяем по последнему тесту или вызову выбранного CLI с учётом допуска и
            временных исключений. Сортировка не меняет маршруты.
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
                            {hidden ? '▸' : '▾'} {combined ? routeId : first?.name} · с ответом{' '}
                            {entries.filter((x) => availability(x) === 0).length} из {counts.get(group)}{' '}
                            ·{' '}
                            {combined
                              ? scope?.gateways?.map((id) => pools.get(id) ?? id).join(' → ')
                              : first?.baseUrl}
                          </button>
                        </th>
                      </tr>
                    )}
                    {!hidden &&
                      entries.map((view, i) => {
                        const { row } = view
                        const found = byId.get(row.connectionId)
                        const item = found?.model === row.model ? found : undefined
                        return (
                          <Fragment key={JSON.stringify([row.connectionId, row.model])}>
                            {group &&
                              order === 'tier' &&
                              (i === 0 || entries[i - 1].row.tier !== row.tier) && (
                                <tr className={c.tierHeading}>
                                  <th colSpan={4}>
                                    {tierLabel(row.tier)}
                                    {row.tier && ' · ' + tierNames[row.tier]}
                                  </th>
                                </tr>
                              )}
                            <tr>
                              <th scope="row">
                                {item?.gatewayId ? (
                                  <>
                                    {(combined || across) && (
                                      <small>
                                        {item.name} · {item.gatewayId}
                                      </small>
                                    )}
                                    <ModelDetails item={item} />
                                    <TierPicker item={item} />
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
                                  {(group || item?.gatewayId ? row.harnesses : harnesses).map((h) => {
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
                                {group || item?.gatewayId ? (
                                  <>
                                    <strong title={row.detail} data-color={catalogStates[row.status][1]}>
                                      {catalogLabel(row)}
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
                                <Calls view={view} metric={isMetric(order) ? order : undefined} />
                              </td>
                            </tr>
                          </Fragment>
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
