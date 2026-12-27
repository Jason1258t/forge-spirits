import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, Pencil, RefreshCw, Trash2 } from 'lucide-react'
import { api } from './api'
import {
  compatibility,
  formats,
  harnessName,
  reference,
  validAddress,
  type Connection,
  type Format,
} from './library'
import {
  metrics,
  metricKeys,
  type Metric,
  tierLabel,
  catalogLabel,
  catalogStates,
  inferenceReasons,
  inferenceStates,
  type ModelEntry,
} from './matrix'
import { ErrorBox, Modal } from './ui'
import type { S } from './types'
import c from './library.module.css'
import s from './style.module.css'

export type Gateway = S['Gateway']
export type Draft = { base?: Gateway; legacy?: Connection[] }
const messages: Record<S['CatalogDetail'], string> = {
  listed: 'Каталог получен',
  saved: 'Настройки сохранены',
  deleted: 'Шлюз удалён',
  denied: 'Провайдер отклонил ключ',
  egress_denied: 'Адрес запрещён политикой выхода',
  rate_limited: 'Достигнут лимит запросов',
  unreachable: 'Нет связи с провайдером',
  invalid_catalog: 'Некорректный или неполный каталог',
  catalog_error: 'Ошибка при получении каталога',
  catalog_unsupported: 'Провайдер не поддерживает каталог',
  missing_key_or_binding: 'Ключ отсутствует или привязан к другому адресу',
  invalid_url: 'Проверьте адрес API',
}
function useGatewayChange(fn: () => Promise<S['GatewayResult']>, done: (message: string) => void) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      const result = await fn()
      if (!['listed', 'saved', 'deleted'].includes(result.detail))
        throw new Error(messages[result.detail] + '. Изменения каталога не применены.')
      return result
    },
    onSuccess: ({ gateway }) =>
      done(gateway ? gateway.name + ' · Моделей в каталоге — ' + gateway.count : messages.deleted),
    onSettled: async () => {
      await Promise.all(
        ['connections', 'gateways', 'model-matrix', 'routes', 'operations'].map((key) =>
          qc.invalidateQueries({ queryKey: [key] }),
        ),
      )
    },
  })
}
export function GatewayEditor({
  draft: { base, legacy },
  close,
  done,
  manual,
}: {
  draft: Draft
  close: () => void
  done: (message: string) => void
  manual: () => void
}) {
  const initial = base ?? legacy?.[0]
  const [name, rename] = useState(initial?.name ?? '')
  const [format, select] = useState<Format>(initial?.format ?? 'openai-chat')
  const [address, change] = useState(initial?.baseUrl ?? '')
  const [keyRef, bind] = useState(initial?.keyRef.startsWith('env:') ? initial.keyRef : '')
  const [env, mode] = useState(!!keyRef)
  const [enabled, toggle] = useState(legacy?.some((item) => item.enabled) || (initial?.enabled ?? true))
  const [key, enter] = useState('')
  const baseUrl = address.trim().replace(/\/+$/, '')
  const valid = validAddress(baseUrl, format)
  const keep =
    base &&
    base.baseUrl === baseUrl &&
    base.format === format &&
    !env &&
    base.keyRef.startsWith('local:')
  const save = useGatewayChange(
    () =>
      api.changeGateway(base?.id ?? '', base?.revision ?? 0, {
        name: name.trim() || new URL(baseUrl).hostname,
        baseUrl,
        format,
        enabled,
        ...(env ? { keyRef } : key ? { apiKey: key } : {}),
        ...(legacy ? { adopt: Object.fromEntries(legacy.map((x) => [x.id, x.revision])) } : {}),
      }),
    done,
  )
  const busy = save.isPending
  const ready = valid && (env ? reference.test(keyRef) : key ? /^[!-~]{1,8192}$/.test(key) : keep)
  const cancel = () => {
    if (!busy) close()
  }
  return (
    <Modal
      title={base ? 'Изменить провайдера' : legacy ? 'Подключить каталог' : 'Добавить шлюз'}
      close={cancel}
    >
      <form
        className={s.form}
        autoComplete="off"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready && !busy) save.mutate()
        }}
      >
        <fieldset className={c.editor} disabled={busy}>
          <label>
            Адрес API
            <input
              required
              type="url"
              disabled={!!legacy}
              value={address}
              onChange={(e) => change(e.target.value)}
              placeholder={
                format === 'anthropic-messages'
                  ? 'https://gateway.example'
                  : 'https://gateway.example/v1'
              }
            />
          </label>
          <small data-color={address && !valid ? 'red' : ''}>
            {format === 'anthropic-messages'
              ? 'Базовый адрес без /v1.'
              : 'Укажите базовый адрес с /v1 в конце.'}{' '}
            HTTPS или локальный HTTP.
          </small>
          {env ? (
            <label>
              Ссылка на ключ
              <input
                value={keyRef}
                disabled={!!legacy}
                onChange={(e) => bind(e.target.value)}
                placeholder="env:API_KEY"
              />
            </label>
          ) : (
            <label>
              API-ключ
              <input
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                required={!keep}
                value={key}
                maxLength={8192}
                onChange={(e) => enter(e.target.value)}
                placeholder={keep ? 'Оставьте пустым, чтобы сохранить ключ' : 'Ключ подписки'}
              />
            </label>
          )}
          <small>
            {env
              ? 'Используется ключ службы и его привязка NAME_BASE_URL.'
              : 'Ключ хранится в закрытом файле на сервере. После сохранения его значение недоступно в панели.'}
          </small>
          {!legacy && (
            <label className={c.check}>
              <input
                type="checkbox"
                checked={env}
                onChange={(e) => {
                  mode(e.target.checked)
                  enter('')
                }}
              />
              Использовать ссылку на ключ службы
            </label>
          )}
          <div className={c.pair}>
            <label>
              Название
              <input
                value={name}
                onChange={(e) => rename(e.target.value)}
                maxLength={128}
                placeholder={valid ? new URL(baseUrl).hostname : 'По адресу API'}
              />
            </label>
            <label>
              Формат API
              <select
                disabled={!!legacy}
                value={format}
                onChange={(e) => select(e.target.value as Format)}
              >
                {Object.entries(formats).map(([v, label]) => (
                  <option key={v} value={v}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <label className={c.check}>
            <input type="checkbox" checked={enabled} onChange={(e) => toggle(e.target.checked)} />
            {legacy ? 'Включить новые модели' : 'Включить модели для маршрутов'}
          </label>
          <small>
            {legacy
              ? 'Совпавшие модели перейдут под управление шлюза с прежними ID и допуском. Остальные профили останутся отдельными. '
              : base
                ? 'При смене адреса, формата или ключа пересохраните маршруты. '
                : ''}
            {base
              ? 'Изменение общего допуска затронет все модели.'
              : 'Загрузим весь каталог без генерации.'}
          </small>
        </fieldset>
        {save.error && <ErrorBox error={save.error} />}
        {!initial && (
          <button type="button" disabled={busy} onClick={manual}>
            Профиль без каталога
          </button>
        )}
        <div className={s.end}>
          <button disabled={busy} type="button" onClick={cancel}>
            Отмена
          </button>
          <button className={s.primary} disabled={busy || !ready}>
            {busy ? 'Проверка…' : base ? 'Сохранить' : 'Загрузить модели'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
const number = (n?: number) => n?.toLocaleString('ru-RU') ?? '—'
const when = (t: string) => new Date(t).toLocaleString('ru-RU')
export function ModelDetails({ item }: { item: Connection }) {
  const info = item.info
  return (
    <>
      <strong>{item.model}</strong>
      <small>
        {info?.owner && info.owner + ' · '}
        {info?.created && new Date(info.created * 1000).toLocaleDateString('ru-RU') + ' · '}v
        {item.revision}
      </small>
    </>
  )
}
const speedNumber = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 4 })
function Measurement({ speed, field }: { speed: S['SpeedStats']; field: Metric }) {
  const d = speed[field]
  const [name, unit] = metrics[field]
  if (!d) return <small>{name} —</small>
  return (
    <small>
      {name} {speedNumber.format(d.median)} {unit} · {d.samples}/{speed.calls}
      {d.p95 !== null && (
        <>
          {' '}
          · p95 {speedNumber.format(d.p95)} {unit}
        </>
      )}
      <br />
      <time dateTime={d.lastAt}>{new Date(d.lastAt).toLocaleString('ru-RU')}</time>
    </small>
  )
}
export function WireStats({
  stats,
  metric,
  selected,
}: {
  stats?: S['PoolStats']
  metric?: Metric
  selected?: boolean
}) {
  const speed = stats?.speed
  const main =
    metric ??
    (speed?.tokensPerSecond
      ? 'tokensPerSecond'
      : speed?.charsPerSecond
        ? 'charsPerSecond'
        : speed?.ttftMs
          ? 'ttftMs'
          : 'durationMs')
  if (!stats) return metric ? <small>Нет замеров</small> : null
  return (
    <>
      {speed ? (
        <>
          <div className={selected ? c.selectedSpeed : undefined}>
            <Measurement speed={speed} field={main} />
          </div>
          <details className={c.speedDetails}>
            <summary>
              Рабочие вызовы · успешно {speed.successes} из {speed.calls}
            </summary>
            <small>Медиана · замеры / вызовы · p95 от 20 замеров · последний замер</small>
            {metricKeys
              .filter((k) => k !== main)
              .map((k) => (
                <div key={k}>
                  <Measurement speed={speed} field={k} />
                </div>
              ))}
          </details>
        </>
      ) : (
        metric && <small>Нет замеров</small>
      )}
      <small title="До 100 последних физических вызовов для этой модели и CLI">
        Вызовы {stats.calls} · ошибки {stats.errors} · неизвестно {stats.unknown}
        <br />
        TTFT p95 {stats.ttftP95Ms == null ? '—' : stats.ttftP95Ms + ' мс'} · выход{' '}
        {stats.outputTokens == null ? '—' : number(stats.outputTokens)}
      </small>
    </>
  )
}
export function TestResult({ value }: { value?: S['Diagnostic'] }) {
  if (!value) return <small>Без теста</small>
  const [label, color] = inferenceStates[value.status]
  return (
    <div>
      <b data-color={color}>{label}</b>
      {value.http > 0 && ' · ' + value.http}
      {value.http === 429 && <small>Ограничение запросов</small>}
      {value.status === 'unknown' && value.latencyMs >= 17990 && <small>Истекло время ожидания</small>}
      <small>
        {when(value.observedAt)} · {value.latencyMs} мс
      </small>
    </div>
  )
}

// Keep the approved set immutable. A closed panel never starts the next POST.
function Batch({ targets, close }: { targets: Connection[]; close: () => void }) {
  const qc = useQueryClient()
  const stop = useRef(false)
  useEffect(
    () => () => {
      stop.current = true
    },
    [],
  )
  const [limit, setLimit] = useState(targets.length)
  const [count, progress] = useState(0)
  const run = useMutation({
    mutationFn: async () => {
      stop.current = false
      let passed = 0
      for (const item of targets.slice(0, limit)) {
        if (stop.current) break
        const result = await api.diagnose(item)
        progress((n) => n + 1)
        if (result.status === 'success') passed++
        if (result.status === 'unknown' || [401, 403, 429].includes(result.http)) break
      }
      return passed
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ['model-matrix'] }),
  })
  return (
    <Modal
      title="Проверить генерацию"
      close={() => {
        if (run.isPending) stop.current = true
        else close()
      }}
    >
      <div className={s.form}>
        <p>
          {targets[0].name} · Выбрано моделей — {targets.length}. Каждой отправим «Reply OK.» с лимитом
          ответа 16 токенов. Провайдер может списать средства. Результаты не входят в рабочую статистику.
        </p>
        <label>
          Лимит запросов
          <input
            type="number"
            min={1}
            max={targets.length}
            value={limit}
            disabled={!run.isIdle}
            onChange={(e) => setLimit(+e.target.value)}
          />
        </label>
        <small>
          В порядке списка, только включённые модели. При отказе доступа, HTTP 429 или неизвестном исходе
          остановимся.
        </small>
        {!run.isIdle && (
          <p role="status">
            Проверено {count} из {limit}
            {run.isSuccess && ' · Успешно — ' + run.data}
            {run.isSuccess && count < limit && ' · Проверка остановлена'}
          </p>
        )}
        {run.error && <ErrorBox error={run.error} />}
        <div className={s.end}>
          <button
            onClick={() => {
              if (run.isPending) stop.current = true
              else close()
            }}
          >
            {run.isPending ? 'Остановить после запроса' : 'Закрыть'}
          </button>
          {run.isIdle && (
            <button
              className={s.primary}
              disabled={!Number.isInteger(limit) || limit < 1 || limit > targets.length}
              onClick={() => run.mutate()}
            >
              Запустить проверку
            </button>
          )}
        </div>
      </div>
    </Modal>
  )
}
function ModelSwitch({ item, disabled = false }: { item: Connection; disabled?: boolean }) {
  const qc = useQueryClient()
  const change = useMutation({
    mutationFn: () => api.saveConnection(item.id, { ...item, enabled: !item.enabled }),
    onSettled: async () => {
      await Promise.all(
        ['connections', 'model-matrix'].map((key) => qc.invalidateQueries({ queryKey: [key] })),
      )
    },
  })
  return (
    <>
      <button
        role="switch"
        className={c.toggle}
        aria-label={'Допуск ' + item.model}
        aria-checked={item.enabled}
        disabled={disabled || change.isPending}
        onClick={() => change.mutate()}
      >
        <i />
        {item.enabled ? 'Включена' : 'Выключена'}
      </button>
      {change.error && <ErrorBox error={change.error} />}
    </>
  )
}
function ModelList({ items, enabled }: { items: Connection[]; enabled: boolean }) {
  const matrix = useQuery({ queryKey: ['model-matrix'], queryFn: api.getModelMatrix })
  const results = new Map(matrix.data?.map((row) => [row.connectionId, row]))
  return (
    <>
      {matrix.error && <ErrorBox error={matrix.error} retry={matrix.refetch} />}
      <div role="list" aria-label="Модели провайдера">
        <div className={c.columns}>
          <span>Модель · владелец</span>
          <span>Контекст / выход</span>
          <span>Совместимые CLI</span>
          <span>Каталог</span>
          <span>Тест генерации</span>
          <span>Последний вызов по CLI</span>
        </div>
        {items.map((item) => (
          <ModelRow disabled={!enabled} key={item.id} item={item} row={results.get(item.id)} />
        ))}
      </div>
    </>
  )
}
function ModelRow({ item, row, disabled }: { item: Connection; row?: ModelEntry; disabled: boolean }) {
  const state = row && row.model === item.model ? row : undefined
  const catalog = state ? catalogStates[state.status] : undefined
  return (
    <div role="listitem" className={c.columns}>
      <div>
        <ModelDetails item={item} />
        <small>{tierLabel(item.tier)}</small>
      </div>
      <div>
        <small className={c.mobileTitle}>Контекст / выход</small>
        {number(item.info?.contextTokens)} / {number(item.info?.outputTokens)}
      </div>
      <div>
        {item.harnesses.map(harnessName).join(' · ')}
        <ModelSwitch item={item} disabled={disabled} />
      </div>
      <div title={state?.detail}>
        {catalog && state ? <strong data-color={catalog[1]}>{catalogLabel(state)}</strong> : '—'}
        {state?.observedAt && <small>{when(state.observedAt)}</small>}
      </div>
      <TestResult value={state?.diagnostic} />
      <div>
        {!state ? (
          '—'
        ) : state.inference?.length ? (
          state.inference.map((call) => (
            <div key={call.harness}>
              {harnessName(call.harness)} ·{' '}
              <b data-color={inferenceStates[call.status][1]}>{inferenceStates[call.status][0]}</b>
              <small>{when(call.observedAt)}</small>
              <WireStats stats={call.stats} />
              {call.reason && <small>{inferenceReasons[call.reason]}</small>}
              {call.retryAfter && <small>Исключён до {when(call.retryAfter)}</small>}
            </div>
          ))
        ) : (
          <small>Нет наблюдений</small>
        )}
      </div>
    </div>
  )
}
export function GatewayGroup({
  gateway: g,
  items,
  edit,
  done,
  filtered,
}: {
  gateway: Gateway
  items: Connection[]
  edit: () => void
  done: (message: string) => void
  filtered: boolean
}) {
  const [open, expand] = useState(false)
  const [batch, test] = useState<Connection[]>()
  const enabled = items.filter((x) => x.enabled)
  useEffect(() => {
    if (filtered) expand(true)
  }, [filtered])
  const [confirm, remove] = useState(false)
  const sync = useGatewayChange(() => api.changeGateway(g.id, g.revision), done)
  const deletion = useGatewayChange(() => api.changeGateway(g.id, g.revision, 'delete'), done)
  const busy = sync.isPending || deletion.isPending
  const expanded = open
  return (
    <article aria-label={g.name} className={c.provider}>
      <div className={c.providerHead}>
        <button className={c.expand} aria-expanded={expanded} onClick={() => expand(!open)}>
          <ChevronRight />
          <span>
            <strong>{g.name}</strong> · моделей — {filtered ? items.length + ' из ' : ''}
            {g.count}{' '}
            <small>
              {g.baseUrl} · {formats[g.format]} ·{' '}
              {g.keyRef.startsWith('env:') ? g.keyRef : 'Ключ сохранён'} ·{' '}
              {g.enabled ? 'Включён' : 'Выключен'}
            </small>
          </span>
        </button>
        <div>
          <span data-color={g.detail === 'listed' ? 'green' : 'orange'}>{messages[g.detail]}</span>
          <small>{when(g.checkedAt)}</small>
        </div>
        <button disabled={busy} className={s.outline} onClick={() => sync.mutate()}>
          <RefreshCw />
          {sync.isPending ? 'Проверка…' : 'Проверить каталог'}
        </button>
        <button
          disabled={busy || !enabled.length}
          className={s.outline}
          onClick={() => {
            expand(true)
            test(enabled)
          }}
        >
          Тест генерации
        </button>
        <button disabled={busy} onClick={edit} aria-label={'Изменить ' + g.name}>
          <Pencil />
        </button>
        <button disabled={busy} onClick={() => remove(true)} aria-label={'Удалить ' + g.name}>
          <Trash2 />
        </button>
      </div>
      {batch && <Batch targets={batch} close={() => test(undefined)} />}
      {sync.error && <ErrorBox error={sync.error} />}
      {expanded &&
        (items.length ? (
          <ModelList items={items} enabled={g.enabled} />
        ) : (
          <p className={c.legend}>
            {g.count ? 'Нет доступных строк. Обновите список.' : 'Провайдер вернул пустой каталог.'}
          </p>
        ))}
      {confirm && (
        <Modal
          title="Удалить провайдера?"
          close={() => {
            if (!busy) remove(false)
          }}
        >
          <p>
            {g.name} · Моделей — {g.count}. Связанные маршруты потребуют пересмотра.
            {g.keyRef.startsWith('local:') && ' Сохранённый ключ будет удалён.'}
          </p>
          {deletion.error && <ErrorBox error={deletion.error} />}
          <div className={s.end}>
            <button disabled={busy} onClick={() => remove(false)}>
              Отмена
            </button>
            <button disabled={busy} className={s.danger} onClick={() => deletion.mutate()}>
              Подтвердить удаление
            </button>
          </div>
        </Modal>
      )}
    </article>
  )
}
export function matchesGateway(g: Gateway, cli: string, state: string) {
  return (
    (!cli || compatibility[g.format].includes(cli)) && (!state || g.enabled === (state === 'enabled'))
  )
}
