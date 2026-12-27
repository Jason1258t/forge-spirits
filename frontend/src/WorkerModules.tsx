import { useState } from 'react'
import { Boxes, Paperclip } from 'lucide-react'
import type { S, Worker } from './types'
import s from './style.module.css'
import css from './workerModules.module.css'

type Source = NonNullable<Worker['attachmentModule']>['source']
const moduleNames: Record<string, string> = {
  tasks: 'Задачи',
  history: 'История и отчёты',
  artifacts: 'Артефакты',
  demo: 'Демонстрационный исполнитель',
  contractor: 'Исполнение задач',
  delivery: 'Проверка доставки',
}
const sources = {
  local: 'Отдельный каталог Worker',
  artifacts: 'Хранилище артефактов Worker',
  off: 'Не развёрнут',
}

export function WorkerModules({
  worker,
  modules,
  pending,
  change,
}: {
  worker: Worker
  modules: S['Module'][]
  pending: boolean
  change: (source: Source) => void
}) {
  const current = worker.attachmentModule
  const [target, choose] = useState<Source>(
    current && current.source !== 'off' ? current.source : 'local',
  )
  const active = current && current.source !== 'off'
  const allowed = worker.actions.includes('configureAttachments')
  return (
    <section className={css.modules} aria-label="Модули Worker">
      <h3>
        <Boxes size={16} />
        Модули Worker
      </h3>
      <section className={css.attachment}>
        <div className={s.between}>
          <strong>
            <Paperclip size={15} />
            Вложения
          </strong>
          <small data-color={active && worker.controlOnline ? 'green' : 'muted'}>
            {!current
              ? 'Недоступен'
              : !worker.controlOnline
                ? 'Нет связи'
                : active
                  ? 'Подключён'
                  : 'Не развёрнут'}
          </small>
        </div>
        {!current ? (
          <small>Этот Worker не поддерживает управление вложениями через панель.</small>
        ) : (
          <>
            <small>
              Для всех проектов этого Worker. Доступ к файлам проверяется отдельно в каждом проекте.
            </small>
            {active && <small>Источник новых файлов · {sources[current.source]}</small>}
            {!worker.controlOnline ? (
              <small>Для изменения модуля дождитесь подключения Worker.</small>
            ) : !allowed ? (
              <small>Нет прав на изменение модуля.</small>
            ) : (
              <>
                <label>
                  Хранилище новых файлов
                  <select
                    value={target}
                    disabled={pending}
                    onChange={(e) => choose(e.target.value as Source)}
                  >
                    <option value="local">{sources.local}</option>
                    <option value="artifacts">{sources.artifacts}</option>
                  </select>
                </label>
                {active && (
                  <small>
                    Смена хранилища не переносит файлы. Отключение закроет доступ через карточки и
                    сохранит данные.
                  </small>
                )}
                <div className={css.actions}>
                  {(!active || target !== current.source) && (
                    <button className={s.primary} disabled={pending} onClick={() => change(target)}>
                      {active ? 'Сменить хранилище' : 'Развернуть вложения'}
                    </button>
                  )}
                  {active && (
                    <button className={s.outline} disabled={pending} onClick={() => change('off')}>
                      Отключить вложения
                    </button>
                  )}
                </div>
              </>
            )}
          </>
        )}
      </section>
      {modules
        .filter((m) => m.id !== 'attachments')
        .map((m) => (
          <div key={m.id} className={css.item}>
            <div className={s.between}>
              <b>{moduleNames[m.id] ?? m.name}</b>
              <small data-color={m.health === 'ready' ? 'green' : 'muted'}>
                {
                  {
                    ready: 'Готов',
                    degraded: 'С ограничениями',
                    unavailable: 'Недоступен',
                    unknown: 'Неизвестно',
                  }[m.health]
                }
              </small>
            </div>
            <small>
              {moduleNames[m.id] ? m.name : m.id} · v{m.version}
            </small>
          </div>
        ))}
    </section>
  )
}
