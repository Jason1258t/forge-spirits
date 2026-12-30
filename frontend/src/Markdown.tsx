import { StaticMarkdown } from 'cm-live-markdown/static'
import { safeURL } from './taskWorkspace'
import c from './task.module.css'

export default function Markdown({ text }: { text: string }) {
  return (
    <StaticMarkdown
      value={text}
      lists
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
        table: ({ children }) => (
          <div className={c.tableScroll} role="region" aria-label="Таблица" tabIndex={0}>
            <table>{children}</table>
          </div>
        ),
      }}
    />
  )
}
