import { lazy, Suspense, useRef, useState } from 'react'
import { Bold, Code, Italic, List, Eye, Pencil } from 'lucide-react'
import { safeURL } from './taskWorkspace'
import c from './task.module.css'

const Markdown = lazy(() => import('react-markdown'))
export function TaskText({ text }: { text: string }) {
  return (
    <div className={c.markdown}>
      <Suspense fallback={<small>Загрузка текста…</small>}>
        <Markdown
          skipHtml
          disallowedElements={['img']}
          urlTransform={(url) => safeURL(url)}
          components={{
            a: ({ href, children }) =>
              href ? (
                <a href={href} target="_blank" rel="noopener noreferrer">
                  {children}
                </a>
              ) : (
                <>{children}</>
              ),
          }}
        >
          {text}
        </Markdown>
      </Suspense>
    </div>
  )
}

export function MarkdownField({
  label,
  value,
  change,
  limit = 16384,
  rows = 4,
}: {
  label: string
  value: string
  change: (v: string) => void
  limit?: number
  rows?: number
}) {
  const field = useRef<HTMLTextAreaElement>(null)
  const [preview, show] = useState(false)
  function format(token: string) {
    const el = field.current
    if (!el) return
    const a = el.selectionStart,
      b = el.selectionEnd
    const selection = value.slice(a, b) || 'текст'
    const formatted =
      token === '- '
        ? selection
            .split('\n')
            .map((x) => token + x)
            .join('\n')
        : token + selection + token
    if (value.length - (b - a) + formatted.length > limit) return
    change(value.slice(0, a) + formatted + value.slice(b))
    el.focus()
    requestAnimationFrame(() =>
      el.setSelectionRange(a + token.length, a + token.length + selection.length),
    )
  }
  return (
    <div className={c.rich}>
      <div className={c.bar}>
        <span>{label}</span>
        {!preview &&
          (
            [
              ['Полужирный', '**', Bold],
              ['Курсив', '*', Italic],
              ['Код', '`', Code],
              ['Список', '- ', List],
            ] as const
          ).map(([name, symbol, Icon]) => (
            <button
              key={name}
              type="button"
              aria-label={name}
              title={name}
              onClick={() => format(symbol)}
            >
              <Icon size={15} />
            </button>
          ))}
        <button
          type="button"
          aria-label={preview ? 'Вернуться к тексту' : 'Предпросмотр Markdown'}
          title="Markdown"
          aria-pressed={preview}
          onClick={() => show(!preview)}
        >
          {preview ? <Pencil /> : <Eye />}
        </button>
      </div>
      {preview ? (
        <TaskText text={value || 'Пока нет текста'} />
      ) : (
        <textarea
          ref={field}
          aria-label={label}
          rows={rows}
          maxLength={limit}
          value={value}
          onChange={(e) => change(e.target.value)}
          onKeyDown={(e) => {
            if ((e.ctrlKey || e.metaKey) && ['KeyB', 'KeyI'].includes(e.code)) {
              e.preventDefault()
              format(e.code === 'KeyB' ? '**' : '*')
            }
          }}
        />
      )}
    </div>
  )
}
