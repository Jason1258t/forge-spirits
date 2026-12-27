import { GatewayEditor, GatewayGroup, matchesGateway, type Draft } from './Gateways'
import { ModelMatrix } from './ModelMatrix'
import { compareModels, routeView, type ModelOrder } from './matrix'
import { ModelSort, useExclusionClock, HarnessSelect, ModuleError, useCatalogProbe } from './libraryUi'
import { Routes } from './Routes'
import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CircleAlert,
  CircleCheck,
  FlaskConical,
  Link2,
  Network,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  Table2,
} from 'lucide-react'
import { api } from './api'
import { demo, Problem } from './types'
import {
  formats,
  compatibility,
  harnessName,
  harnessNames,
  reference,
  validAddress,
  type Settings,
  type Connection,
} from './library'
import { ErrorBox, Loading, Modal, Select } from './ui'
import s from './style.module.css'
import c from './library.module.css'

export { HarnessSelect, ModuleError } from './libraryUi'
const empty: Settings = {
  name: '',
  format: 'openai-chat',
  baseUrl: '',
  model: '',
  keyRef: '',
  revision: 0,
  enabled: false,
}
function Editor({
  base,
  close,
  done,
}: {
  base?: Connection
  close: () => void
  done: (v: Connection) => void
}) {
  const [id, identify] = useState(base?.id ?? '')
  const [config, update] = useState<Settings>(base ?? empty)
  const [invalidRef, warn] = useState(false)
  const qc = useQueryClient()
  const save = useMutation({ mutationFn: () => api.saveConnection(id, config), onSuccess: done })
  const conflict =
    save.error instanceof Problem &&
    (['revision_conflict', 'state_conflict'].includes(save.error.code) ||
      save.error.status === 412 ||
      save.error.status === 409)
  const reread = useMutation({
    mutationFn: async () => {
      const items = await api.connections()
      qc.setQueryData(['connections'], items)
      return items.find((item) => item.id === id) ?? null
    },
    onSuccess: (current) => {
      if (base && current) {
        update({ ...config, revision: current.revision })
        save.reset()
      }
    },
  })
  const badUrl = !!config.baseUrl && !validAddress(config.baseUrl, config.format)
  const validId = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(id)
  const valid =
    validId &&
    config.name.trim() &&
    config.model.trim() &&
    validAddress(config.baseUrl, config.format) &&
    reference.test(config.keyRef) &&
    !invalidRef &&
    !conflict
  const busy = save.isPending || reread.isPending
  const field = (k: 'name' | 'baseUrl' | 'model', placeholder: string) => (
    <input
      required
      value={config[k]}
      placeholder={placeholder}
      autoComplete="off"
      spellCheck={false}
      onChange={(e) => update({ ...config, [k]: e.target.value })}
    />
  )
  const cancel = () => {
    if (!busy) close()
  }
  return (
    <Modal title={base ? 'Изменить подключение' : 'Новое подключение'} close={cancel}>
      <form
        className={s.form}
        autoComplete="off"
        onSubmit={(e) => {
          e.preventDefault()
          if (!busy && valid) save.mutate()
        }}
      >
        <fieldset className={c.editor} disabled={busy}>
          <div className={c.pair}>
            <label>Название{field('name', 'Основной шлюз')}</label>
            <label>
              Идентификатор
              <input
                required
                maxLength={128}
                value={id}
                disabled={!!base}
                placeholder="main-api"
                onChange={(e) => {
                  identify(e.target.value)
                  save.reset()
                  reread.reset()
                }}
              />
            </label>
          </div>
          {id && !validId && (
            <small data-color="red">
              Начните ID с латинской буквы или цифры. Допустимы точка, дефис и подчёркивание.
            </small>
          )}
          <label>
            Формат API
            <select
              value={config.format}
              onChange={(e) => update({ ...config, format: e.target.value as Settings['format'] })}
            >
              {Object.entries(formats).map(([v, name]) => (
                <option value={v} key={v}>
                  {name}
                </option>
              ))}
            </select>
          </label>
          <small>
            {base && base.format === config.format
              ? 'Совместимые harness · ' + (base.harnesses.map(harnessName).join(', ') || 'нет')
              : 'Ориентировочно · ' +
                compatibility[config.format].map(harnessName).join(', ') +
                '. После сохранения сверим с сервером.'}
          </small>
          <label>
            Адрес API
            {field(
              'baseUrl',
              config.format === 'anthropic-messages'
                ? 'https://gateway.example'
                : 'https://gateway.example/v1',
            )}
          </label>
          <small data-color={badUrl ? 'red' : ''}>
            {config.format === 'anthropic-messages'
              ? 'Для Anthropic укажите базу без /v1.'
              : 'Для OpenAI добавьте /v1 в конце.'}{' '}
            HTTPS без учётных данных и параметров. HTTP только для loopback.
          </small>
          <label>Модель{field('model', 'provider/model-id')}</label>
          <label>
            Ссылка на ключ
            <input
              required
              value={config.keyRef}
              placeholder="env:MODEL_API_KEY"
              spellCheck={false}
              autoComplete="off"
              aria-invalid={invalidRef}
              onChange={(e) => {
                const v = e.target.value
                const allowed = 'env:'.startsWith(v) || reference.test(v)
                warn(!allowed)
                update({ ...config, keyRef: allowed ? v : '' })
              }}
            />
          </label>
          <small data-color={invalidRef ? 'red' : ''}>
            {invalidRef ? 'Недопустимая ссылка. ' : ''}Только env:NAME. На машине задайте ключ в{' '}
            <code>{reference.test(config.keyRef) ? config.keyRef.slice(4) : 'NAME'}</code>, адрес API в{' '}
            <code>{reference.test(config.keyRef) ? config.keyRef.slice(4) : 'NAME'}_BASE_URL</code>. Не
            вставляйте сам ключ.
          </small>
          <label className={c.check}>
            <input
              type="checkbox"
              checked={config.enabled}
              onChange={(e) => update({ ...config, enabled: e.target.checked })}
            />
            Включить подключение
          </label>
        </fieldset>
        {save.error && <ErrorBox error={save.error} />}
        {conflict && (
          <button type="button" className={s.outline} disabled={busy} onClick={() => reread.mutate()}>
            Перечитать настройки
          </button>
        )}
        {reread.error && <ErrorBox error={reread.error} />}
        {reread.data === null && (
          <div role="alert">Подключение удалено. Создайте новое с другим ID.</div>
        )}
        {reread.data && (
          <div className={s.notice}>
            {base
              ? 'Сравните с серверной версией. Сохранение заменит её вашим черновиком.'
              : 'Этот ID занят. Выберите другой.'}
            <p>
              {reread.data.name} · v{reread.data.revision} ·{' '}
              {reread.data.enabled ? 'Включено' : 'Выключено'}
            </p>
            <code>
              {formats[reread.data.format]} · {reread.data.model} · {reread.data.baseUrl} ·{' '}
              {reread.data.keyRef}
            </code>
          </div>
        )}
        <div className={s.end}>
          <button type="button" disabled={busy} onClick={cancel}>
            Отмена
          </button>
          <button disabled={busy || !valid} className={s.primary}>
            {save.isPending ? 'Сохранение…' : 'Сохранить'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

function Tile({
  item,
  edit,
  remove,
  done,
}: {
  item: Connection
  edit: () => void
  remove: () => void
  done: (v: Connection) => void
}) {
  const test = useCatalogProbe(item)
  const toggle = useMutation({
    mutationFn: () => api.saveConnection(item.id, { ...item, enabled: !item.enabled }),
    onSuccess: done,
  })
  const busy = test.busy || toggle.isPending
  const result = test.data
  return (
    <article className={c.manual} aria-label={item.name}>
      <div className={c.providerHead}>
        <div className={c.title}>
          <strong>
            {item.name} · {item.model}
          </strong>
          <small>
            {item.id} · v{item.revision} · {item.harnesses.map(harnessName).join(' · ')}
          </small>
        </div>
        <button
          role="switch"
          aria-label={'Подключение ' + item.name}
          aria-checked={item.enabled}
          className={c.toggle}
          disabled={busy}
          onClick={() => toggle.mutate()}
        >
          <span>{item.enabled ? 'Включено' : 'Выключено'}</span>
          <i />
        </button>
        <button disabled={busy} className={s.outline} onClick={() => test.mutate()}>
          <FlaskConical />
          {test.busy ? 'Проверка…' : 'Проверить каталог'}
        </button>
        <button disabled={busy} onClick={edit}>
          <Pencil />
          Изменить
        </button>
        <button disabled={busy} aria-label={'Удалить ' + item.name} onClick={remove}>
          <Trash2 />
        </button>
      </div>
      {(toggle.error || test.error) && <ErrorBox error={(toggle.error ?? test.error)!} />}
      {result && (
        <div className={c.result} role="status" data-color={result.ok ? 'green' : 'red'}>
          {result.ok ? <CircleCheck /> : <CircleAlert />}
          <div>
            <b>
              {result.ok ? 'Проверка пройдена' : 'Проверка не пройдена'} · {result.latencyMs} мс
            </b>
            <p>{result.detail}</p>
          </div>
        </div>
      )}
    </article>
  )
}

function Library() {
  const qc = useQueryClient()
  const query = useQuery({ queryKey: ['connections'], queryFn: api.connections })
  const providers = useQuery({ queryKey: ['gateways'], queryFn: api.gateways, enabled: !demo })
  const [draft, setDraft] = useState<Draft>()
  const [editor, setEditor] = useState<Connection | 'new'>()
  const [target, remove] = useState<Connection>()
  const [text, search] = useState('')
  const [harness, filter] = useState('')
  const [state, choose] = useState('')
  const [notice, announce] = useState('')
  const [order, sort] = useState<ModelOrder>('availability')
  const matrix = useQuery({
    queryKey: ['model-matrix'],
    queryFn: api.getModelMatrix,
    enabled: !!providers.data?.length,
  })
  const now = useExclusionClock(matrix.data ?? [])
  const views = new Map(
    (matrix.error ? [] : (matrix.data ?? [])).map((row) => [
      row.connectionId,
      routeView(row, harness, now),
    ]),
  )
  const rows = query.data ?? []
  const visible = rows.filter(
    (x) =>
      (!harness || x.harnesses.includes(harness)) &&
      (!state || x.enabled === (state === 'enabled')) &&
      [x.id, x.name, x.model, x.baseUrl, x.info?.owner, formats[x.format]]
        .join(' ')
        .toLowerCase()
        .includes(text.toLowerCase().trim()),
  )
  const groups = (providers.data ?? [])
    .map((g) => ({
      g,
      items: visible
        .filter((x) => x.gatewayId === g.id)
        .sort((a, b) => {
          const x = views.get(a.id),
            y = views.get(b.id)
          if (!x || !y) return Number(!x) - Number(!y) || a.model.localeCompare(b.model)
          return compareModels(x, y, order)
        }),
    }))
    .filter(
      ({ g, items }) =>
        items.length ||
        (!g.count &&
          matchesGateway(g, harness, state) &&
          [g.name, g.baseUrl].join(' ').toLowerCase().includes(text.toLowerCase().trim())),
    )
  const manual = new Map<string, Connection[]>()
  for (const item of rows) {
    if (item.gatewayId) continue
    const binding = JSON.stringify([item.baseUrl, item.format, item.keyRef])
    if (!manual.has(binding)) manual.set(binding, [])
    manual.get(binding)!.push(item)
  }
  const options = Array.from(
    new Set([...Object.keys(harnessNames), ...rows.flatMap((x) => x.harnesses)]),
  )
  function reset() {
    search('')
    filter('')
    choose('')
  }
  function done(saved: Connection) {
    qc.setQueryData<Connection[]>(['connections'], (prev) =>
      prev?.some((x) => x.id === saved.id)
        ? prev.map((x) => (x.id === saved.id ? saved : x))
        : [saved, ...(prev ?? [])],
    )
    announce(saved.name + ' · ' + (saved.enabled ? 'Включено' : 'Выключено') + ' · v' + saved.revision)
    void query.refetch()
  }
  const deletion = useMutation({
    mutationFn: api.deleteConnection,
    onSuccess: (_, removed) => {
      remove(undefined)
      announce('Удалено · ' + removed.name)
      qc.setQueryData<Connection[]>(['connections'], (prev) => prev?.filter((x) => x.id !== removed.id))
      void query.refetch()
    },
  })
  const close = () => {
    if (!deletion.isPending) {
      remove(undefined)
      deletion.reset()
    }
  }
  return (
    <>
      <div className={c.heading}>
        <div>
          <h1>Подключения</h1>
          <p>
            {demo
              ? 'Демо. Проверка каталога моделей имитируется локально.'
              : 'Подключите провайдера по адресу API и ключу. Проверка каталога не расходует токены генерации.'}
          </p>
        </div>
        <button
          disabled={!query.data || !!query.error}
          className={s.primary}
          onClick={() => (demo ? setEditor('new') : setDraft({}))}
        >
          <Plus />
          Добавить подключение
        </button>
      </div>
      <div className={c.filters}>
        <label className={s.search}>
          <Search />
          <input
            type="search"
            aria-label="Поиск подключений"
            value={text}
            placeholder="Название, модель или адрес"
            onChange={(e) => search(e.target.value)}
          />
        </label>
        {!!providers.data?.length && <ModelSort order={order} change={sort} />}
        <HarnessSelect value={harness} change={filter} options={options} />
        <Select
          value={state}
          label="Состояние подключения"
          onChange={choose}
          content={
            state === 'enabled' ? 'Включённые' : state === 'disabled' ? 'Выключенные' : 'Все состояния'
          }
        >
          <option value="">Все состояния</option>
          <option value="enabled">Включённые</option>
          <option value="disabled">Выключенные</option>
        </Select>
        <button
          aria-label="Обновить подключения"
          disabled={query.isFetching}
          onClick={() => {
            announce('')
            if (!demo) void providers.refetch()
            if (providers.data?.length) void matrix.refetch()
            void query.refetch()
          }}
        >
          <RefreshCw />
        </button>
      </div>
      {notice && (
        <div role="status" className={c.notice}>
          {notice}
        </div>
      )}
      {providers.error && <ModuleError error={providers.error} retry={providers.refetch} />}
      {draft && (
        <GatewayEditor
          draft={draft}
          close={() => setDraft(undefined)}
          manual={() => {
            setDraft(undefined)
            setEditor('new')
          }}
          done={(msg) => {
            reset()
            announce(msg)
            setDraft(undefined)
          }}
        />
      )}
      {query.error ? (
        <ModuleError error={query.error} retry={query.refetch} />
      ) : query.isPending || (!demo && providers.isPending) ? (
        <Loading />
      ) : groups.length || visible.some((x) => !x.gatewayId) ? (
        <div className={c.providers}>
          {groups.map(({ g, items }) => (
            <GatewayGroup
              key={g.id}
              gateway={g}
              items={items}
              filtered={!!text.trim()}
              edit={() => setDraft({ base: g })}
              done={announce}
            />
          ))}
          {[...manual.entries()].map(([key, legacy]) => {
            const subset = legacy.filter((x) => visible.includes(x))
            const first = legacy[0]
            if (!subset.length) return null
            return (
              <section className={c.provider} key={key}>
                <div className={c.providerHead}>
                  <div className={c.title}>
                    <strong>{new URL(first.baseUrl).host}</strong>
                    <small>
                      {first.baseUrl} · {formats[first.format]} · {first.keyRef}
                    </small>
                  </div>
                  {!demo && (
                    <button className={s.outline} onClick={() => setDraft({ legacy })}>
                      Подключить каталог
                    </button>
                  )}
                </div>
                {subset.map((item) => (
                  <Tile
                    key={item.id + '/' + item.revision}
                    item={item}
                    edit={() => setEditor(item)}
                    remove={() => remove(item)}
                    done={done}
                  />
                ))}
              </section>
            )
          })}
        </div>
      ) : (
        <div className={c.empty}>
          <Network />
          <h2>{rows.length ? 'Нет совпадений' : 'Подключений пока нет'}</h2>
          {rows.length > 0 && (
            <button className={s.outline} onClick={reset}>
              Сбросить фильтры
            </button>
          )}
        </div>
      )}
      {editor && (
        <Editor
          base={editor === 'new' ? undefined : editor}
          close={() => setEditor(undefined)}
          done={(saved) => {
            reset()
            setEditor(undefined)
            done(saved)
          }}
        />
      )}
      {target && (
        <Modal title="Удалить подключение?" close={close}>
          <p>
            {target.name} · {target.model} · v{target.revision}
          </p>
          {deletion.error && <ErrorBox error={deletion.error} />}
          <div className={s.end}>
            <button disabled={deletion.isPending} onClick={close}>
              Отмена
            </button>
            <button
              disabled={deletion.isPending}
              className={s.danger}
              onClick={() => deletion.mutate(target)}
            >
              Подтвердить удаление
            </button>
          </div>
        </Modal>
      )}
    </>
  )
}

export function Connections() {
  const [section, show] = useState<'library' | 'routes' | 'matrix'>('library')
  return (
    <main className={c.page}>
      <div role="group" aria-label="Настройки подключений" className={c.sections}>
        <button aria-pressed={section === 'library'} onClick={() => show('library')}>
          <Link2 />
          Библиотека
        </button>
        <button aria-pressed={section === 'routes'} onClick={() => show('routes')}>
          <Network />
          Маршруты
        </button>
        <button aria-pressed={section === 'matrix'} onClick={() => show('matrix')}>
          <Table2 />
          Матрица моделей
        </button>
      </div>
      {section === 'matrix' ? <ModelMatrix /> : section === 'routes' ? <Routes /> : <Library />}
    </main>
  )
}
