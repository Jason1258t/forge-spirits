import { useState, useRef, useEffect } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Download, Eye, Paperclip, Unlink, X } from 'lucide-react'
import { api, http, send } from './api'
import { Problem, type S, type Task } from './types'
import { ErrorBox } from './ui'
import type { FileRef } from './taskWorkspace'
import s from './style.module.css'
import c from './task.module.css'

export async function checksum(blob: Blob) {
  const digest = await crypto.subtle.digest('SHA-256', await blob.arrayBuffer())
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('')
}

export function Upload({
  project,
  add,
  busy,
  diagnostic = false,
}: {
  project: string
  add: (file: FileRef) => void
  busy: (busy: boolean) => void
  diagnostic?: boolean
}) {
  const [purpose, choose] = useState(diagnostic ? 'diagnostic' : 'input')
  const [pct, progress] = useState(0)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  const upload = useMutation({
    mutationFn: async ({ file, purpose }: { file: File; purpose: string }) => {
      if (!file.size || file.size > 8 * 1024 * 1024) throw new Error('Выберите непустой файл до 8 МиБ.')
      const controller = (active.current = new AbortController())
      const sha256 = await checksum(file)
      controller.signal.throwIfAborted()
      const path = '/projects/' + encodeURIComponent(project) + '/task-uploads'
      const body = { name: file.name, purpose, sha256, sizeBytes: file.size }
      // Only a fingerprint and the original key survive an interrupted transfer.
      return send<FileRef>(
        path,
        { method: 'POST', body },
        {
          ...http,
          request: (_, __, key) =>
            new Promise((resolve, reject) => {
              if (!key || controller.signal.aborted) return reject(new Error('Загрузка прервана'))
              const req = new XMLHttpRequest()
              req.open('POST', '/api/v1' + path)
              req.timeout = 30000
              req.responseType = 'json'
              req.setRequestHeader('Content-Type', 'application/octet-stream')
              req.setRequestHeader('X-File-Name', encodeURIComponent(file.name))
              req.setRequestHeader('X-File-Purpose', purpose)
              req.setRequestHeader('X-File-SHA256', sha256)
              req.setRequestHeader('Idempotency-Key', key)
              req.upload.onprogress = (e) => {
                if (e.lengthComputable) progress(Math.round((e.loaded / e.total) * 100))
              }
              req.onerror = req.ontimeout = req.onabort = () => reject(new Error('Передача прервана'))
              req.onload = () => {
                if (req.status >= 200 && req.status < 300) resolve(req.response)
                else if (req.status >= 400 && req.status < 500)
                  reject(
                    new Problem(
                      req.response?.code ?? 'invalid_request',
                      req.response?.message ?? 'Файл не принят',
                    ),
                  )
                else reject(new Error('Нет подтверждения загрузки'))
              }
              controller.signal.addEventListener('abort', () => req.abort(), { once: true })
              req.send(file)
            }),
        },
        (ref) => {
          if (
            !ref?.id ||
            ref.name !== file.name ||
            ref.sizeBytes !== file.size ||
            ref.sha256 !== sha256 ||
            ref.purpose !== purpose
          )
            throw new Error('Файл не совпадает')
        },
      )
    },
    onMutate: () => {
      busy(true)
      progress(0)
    },
    onSuccess: add,
    onSettled: () => {
      active.current = null
      busy(false)
    },
  })
  return (
    <section className={c.stack}>
      {!diagnostic && (
        <label>
          Назначение файла
          <select disabled={upload.isPending} value={purpose} onChange={(e) => choose(e.target.value)}>
            <option value="input">Материал для исполнителя</option>
            <option value="diagnostic">Диагностика</option>
          </select>
        </label>
      )}
      <label>
        Прикрепить файл
        <input
          type="file"
          disabled={upload.isPending}
          onChange={(e) => {
            const file = e.target.files?.[0]
            if (file) upload.mutate({ file, purpose })
            e.target.value = ''
          }}
        />
      </label>
      <small>До 8 МиБ на файл, до 64 МиБ на задачу. Привязка после сохранения.</small>
      {upload.isPending && (
        <div className={c.row}>
          <progress aria-label="Загрузка файла" max={100} value={pct} />
          {pct}%
          <button type="button" onClick={() => active.current?.abort()}>
            Прервать
          </button>
        </div>
      )}
      {upload.error && (
        <>
          <ErrorBox error={upload.error} />
          {upload.error instanceof Problem && upload.error.code === 'outcome_unknown' && (
            <button type="button" onClick={() => upload.mutate(upload.variables!)}>
              Сверить и повторить
            </button>
          )}
        </>
      )}
    </section>
  )
}

export function FileRow({ file, task, remove }: { file: FileRef; task?: Task; remove?: () => void }) {
  const [preview, show] = useState<string>()
  const read = useMutation({
    mutationFn: async (view: boolean) => {
      const blob = await api.attachment(task!, file.id)
      if (blob.size !== file.sizeBytes || (await checksum(blob)) !== file.sha256)
        throw new Error('Файл не совпал по размеру или SHA-256.')
      if (view) return show((await blob.slice(0, 65536).text()) + (blob.size > 65536 ? '\n…' : ''))
      const a = document.createElement('a')
      a.href = URL.createObjectURL(new Blob([blob], { type: 'application/octet-stream' }))
      a.download = file.name
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 30000)
    },
  })
  return (
    <div className={c.file}>
      <div className={c.row}>
        <Paperclip size={15} />
        <strong>{file.name}</strong>
        <small>
          {file.purpose === 'input' ? 'Для исполнителя' : 'Диагностика'} ·{' '}
          {file.sizeBytes.toLocaleString('ru-RU')} Б
        </small>
        <span className={s.spacer} />
        {task && (
          <>
            {(/^text\//.test(file.mediaType) || /\.(txt|log|md|json|csv)$/i.test(file.name)) && (
              <button
                type="button"
                disabled={read.isPending}
                aria-label={'Просмотреть ' + file.name}
                onClick={() => (preview === undefined ? read.mutate(true) : show(undefined))}
              >
                {preview === undefined ? <Eye /> : <X />}
              </button>
            )}
            <button
              type="button"
              disabled={read.isPending}
              aria-label={'Скачать ' + file.name}
              onClick={() => read.mutate(false)}
            >
              <Download />
            </button>
          </>
        )}
        {remove && (
          <button type="button" aria-label={'Отвязать ' + file.name} onClick={remove}>
            <Unlink />
          </button>
        )}
      </div>
      <code>SHA-256 {file.sha256}</code>
      {read.error && <ErrorBox error={read.error} />}
      {preview !== undefined && <pre>{preview}</pre>}
    </div>
  )
}

export function AttachmentUnavailable({
  status,
}: {
  status?: S['TaskCapabilities']['attachmentStatus']
}) {
  return (
    <small role="status">
      {status === 'disabled'
        ? 'Вложения отключены. В разделе «Исполнители» откройте «Модули Worker» и выберите «Развернуть вложения».'
        : status === 'unavailable'
          ? 'Вложения недоступны. Проверьте связь с Worker и доступ к хранилищу.'
          : 'Вложения недоступны. Подключите Worker с поддержкой модуля вложений.'}
    </small>
  )
}
