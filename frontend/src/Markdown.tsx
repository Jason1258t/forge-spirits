import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { safeURL } from './taskWorkspace'
import c from './task.module.css'

export default function Markdown({ text }: { text: string }) {
  return (
    <ReactMarkdown
      remarkPlugins={[remarkGfm]}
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
        table: ({ children }) => (
          <div className={c.tableScroll} role="region" aria-label="Таблица" tabIndex={0}>
            <table>{children}</table>
          </div>
        ),
      }}
    >
      {text}
    </ReactMarkdown>
  )
}
