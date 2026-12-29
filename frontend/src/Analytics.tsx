import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  ChartNoAxesColumn,
  CheckCheck,
  Layers3,
  RefreshCw,
  Search,
  TriangleAlert,
} from 'lucide-react'
import { api } from './api'
import { demo } from './types'
import { coverage, harnessName, summarize } from './library'
import { Loading, Select } from './ui'
import { HarnessSelect, ModuleError } from './Connections'
import s from './style.module.css'
import c from './library.module.css'

const originName = (key: string) =>
  new Map([
    ['live', 'Рабочие запросы'],
    ['benchmark', 'Бенчмарки'],
    ['replay', 'Воспроизведение'],
    ['probe', 'Диагностика'],
    ['demo', 'Демонстрация'],
  ]).get(key) ?? key
const number = (n: number | null) => (n == null ? '—' : n.toLocaleString('ru-RU'))
export function Analytics() {
  const query = useQuery({ queryKey: ['analytics'], queryFn: api.analytics })
  const [source, pick] = useState('live')
  const [harness, select] = useState('')
  const [text, search] = useState('')
  const rows = query.data?.items ?? []
  const incomplete = query.data?.incomplete
  const sources = Array.from(new Set(rows.map((r) => r.origin)))
  const origin = sources.includes(source) ? source : sources[0]
  const sample = rows.filter((r) => r.origin === origin)
  const visible = sample.filter(
    (r) =>
      (!harness || harness === r.harness) && r.model.toLowerCase().includes(text.toLowerCase().trim()),
  )
  const total = summarize(visible)
  const { unknown, samples, known } = coverage(visible)
  const checked = total.passed + total.failed
  return (
    <main className={c.page}>
      <div className={c.heading}>
        <div>
          <h1>Аналитика</h1>
          <p>
            {demo ? 'Демо. Все показатели синтетические.' : 'Все проекты в экспорте · за всё время'}
            {query.data?.exportedAt && (
              <> · Экспорт {new Date(query.data.exportedAt).toLocaleString('ru-RU')}</>
            )}
          </p>
        </div>
        <button className={s.outline} disabled={query.isFetching} onClick={() => void query.refetch()}>
          <RefreshCw />
          Обновить
        </button>
      </div>
      {!query.error && incomplete && (
        <div className={c.result} role="status">
          <TriangleAlert data-color="orange" aria-hidden="true" />
          <div>
            <strong>Данные могут быть неполными</strong>
            <p>
              Часть наблюдений могла не попасть в сводку. Показаны только сохранённые данные. Проверьте
              очередь аналитики и последний экспорт.
            </p>
          </div>
        </div>
      )}
      {query.error ? (
        <ModuleError error={query.error} retry={query.refetch} />
      ) : query.isPending ? (
        <Loading />
      ) : !rows.length ? (
        <div className={c.empty}>
          <ChartNoAxesColumn />
          <h2>{incomplete ? 'Нет сохранённых наблюдений' : 'Пока нет наблюдений'}</h2>
          {!incomplete && <p>Данные появятся после работы исполнителей.</p>}
        </div>
      ) : (
        <>
          <div className={c.filters}>
            <label className={s.search}>
              <Search />
              <input
                type="search"
                aria-label="Поиск модели"
                value={text}
                placeholder="Поиск модели"
                onChange={(e) => search(e.target.value)}
              />
            </label>
            <Select
              label="Источник"
              value={origin}
              onChange={(v) => {
                pick(v)
                select('')
                search('')
              }}
              content={
                <>
                  <Layers3 />
                  {originName(origin)}
                </>
              }
            >
              {sources.map((x) => (
                <option key={x} value={x}>
                  {originName(x)}
                </option>
              ))}
            </Select>
            <HarnessSelect
              value={harness}
              change={select}
              options={Array.from(new Set(sample.map((r) => r.harness)))}
            />
          </div>
          {!visible.length ? (
            <div className={c.empty}>
              <h2>Нет совпадений</h2>
              <button
                className={s.outline}
                onClick={() => {
                  search('')
                  select('')
                }}
              >
                Сбросить фильтры
              </button>
            </div>
          ) : (
            <>
              <section className={c.stats} aria-label="Сводка">
                {[
                  ['Логические запросы', number(total.requests), Layers3, 'iris'],
                  ['Физические вызовы', number(total.calls), Activity, 'blue'],
                  ['Ошибки вызовов', number(total.errors), TriangleAlert, 'orange'],
                  [
                    'Проверки пакетов',
                    checked ? number(total.passed) + ' / ' + number(checked) : '—',
                    CheckCheck,
                    'green',
                  ],
                ].map(([label, value, Icon, color]) => (
                  <div key={String(label)}>
                    <span>
                      <Icon data-color={String(color)} />
                      {String(label)}
                    </span>
                    <strong>{String(value)}</strong>
                  </div>
                ))}
              </section>
              <div className={c.breakdown}>
                <div className={c.tableHead}>
                  <h2>Модели и исполнение</h2>
                  <span>{originName(origin)}</span>
                </div>
                <div className={c.foot}>
                  Запрос учитывается у выбранной модели. Каждый вызов учитывается у модели, к которой
                  обратился шлюз.
                  {visible.some((row) => row.calls !== row.requests) &&
                    ' При смене маршрута у резервной модели могут быть вызовы без собственных запросов.'}
                </div>
                <table aria-label="Статистика моделей">
                  <thead>
                    <tr>
                      {[
                        'Модель',
                        'Harness',
                        'Запросы',
                        'Вызовы',
                        'Ошибки',
                        'Исход неизвестен',
                        'TTFT p95',
                        'Токены выхода',
                        'Проверки пройдены',
                      ].map((h) => (
                        <th key={h} scope="col">
                          {h}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {visible.map((row, i) => (
                      <tr key={i}>
                        <th scope="row">{row.model}</th>
                        <td data-label="Harness">{harnessName(row.harness)}</td>
                        <td data-label="Запросы">{number(row.requests)}</td>
                        <td data-label="Вызовы">
                          {number(row.calls)}
                          {!!row.reroutedCalls && (
                            <small>С другой модели · {number(row.reroutedCalls)}</small>
                          )}
                          {!!row.unmatchedCalls && (
                            <small>Без связи с запросом · {number(row.unmatchedCalls)}</small>
                          )}
                        </td>
                        <td data-label="Ошибки" data-color={row.errors ? 'orange' : ''}>
                          {number(row.errors)}
                        </td>
                        <td data-label="Исход неизвестен">{number(row.unknownCalls ?? null)}</td>
                        <td data-label="TTFT p95">
                          {row.ttftP95Ms == null || (row.ttftSamples ?? row.calls) < 20
                            ? '—'
                            : number(row.ttftP95Ms) + ' мс'}
                          {row.ttftSamples != null && <small>Замеров · {number(row.ttftSamples)}</small>}
                        </td>
                        <td data-label="Токены выхода">
                          {number(row.outputTokens ?? row.knownOutputTokens ?? null)}
                          {row.tokenSamples != null && row.calls > 0 && (
                            <small>
                              Вызовы · {number(row.tokenSamples)} из {number(row.calls)}
                            </small>
                          )}
                        </td>
                        <td data-label="Проверки пройдены">
                          {row.passed + row.failed
                            ? number(row.passed) + ' / ' + number(row.passed + row.failed)
                            : '—'}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                <div className={c.foot}>
                  Вызовы с неизвестным исходом · {number(unknown)}
                  <br />
                  Известные токены выхода · {number(known)}
                  {samples != null &&
                    ' по ' + number(samples) + ' из ' + number(total.calls) + ' вызовов'}
                  {!!total.calls && total.outputTokens == null && ' (есть пропуски)'}
                </div>
              </div>
              <div className={c.legend}>
                <p>
                  TTFT p95 — время до первого фрагмента текста. Для расчёта нужно 20 замеров. Токены
                  суммируются только по вызовам с известным расходом.
                </p>
                <p>
                  Проверки пакетов — пройденные из всех с известным вердиктом. Прочерк означает нехватку
                  данных. Успешный ответ модели не подтверждает качество результата.
                </p>
              </div>
            </>
          )}
        </>
      )}
    </main>
  )
}
