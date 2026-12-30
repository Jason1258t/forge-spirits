import { useId, useState, type CSSProperties } from 'react'
import type { Worker } from './types'
import { Online, spiritHue } from './ui'
import c from './spiritScene.module.css'

export function SpiritScene({ worker }: { worker: Worker }) {
  const gradient = useId()
  const [spark, ignite] = useState(0)
  const label = 'Зажечь огонёк · ' + worker.name
  return (
    <div className={c.scene} style={{ '--hue': spiritHue(worker.workerId) } as CSSProperties}>
      <button
        type="button"
        className={c.stage}
        aria-label={label}
        title={label}
        onPointerMove={({ currentTarget: el, clientX }) => {
          const box = el.getBoundingClientRect()
          el.style.setProperty('--drift', ((clientX - box.left) / box.width - 0.5) * 32 + 'px')
        }}
        onPointerLeave={({ currentTarget }) => currentTarget.style.removeProperty('--drift')}
        onClick={() => ignite((value) => value + 1)}
      >
        <span className={c.aura} aria-hidden="true">
          <svg className={c.sprite} viewBox="-90 -64 180 106">
            <defs>
              <linearGradient id={gradient} x2="0" y2="1">
                <stop stopColor="#ff7d42" stopOpacity=".4" />
                <stop offset=".48" stopColor="#ff9741" />
                <stop offset=".82" stopColor="#ffcf70" />
                <stop offset="1" stopColor="#fff5bf" />
              </linearGradient>
            </defs>
            <ellipse className={c.reflection} cy="32" rx="18" ry="1.1" fill="#ffdf94" />
            <g className={c.bob}>
              <path
                className={c.flame}
                fill={'url(#' + gradient + ')'}
                d="M0 25 C-19 25 -29 12 -18 -9 Q-19 -1 -13 1 C-15 -15 5 -19 2 -36 C19 -24 7 -10 15 -4 Q20 -7 19 -13 C30 8 21 25 0 25Z"
              />
              <path
                className={c.heart}
                fill="#fff1bc"
                d="M0 23C-17 23 -21 9 -10 -3Q-10 4 -8 3Q-4 -9 4 -14Q3 -6 11 0C22 10 14 23 0 23Z"
              />
              <ellipse cy="12" rx="12" ry="9" fill="#fffae4" />
              <path
                className={c.eyes}
                stroke="#452625"
                strokeWidth="3"
                strokeLinecap="round"
                d="M-5 8v4M5 8v4"
              />
              <path className={c.wisp} fill="#ffd797" d="M-17 -12q-5 -3 2 -10q-2 5 -2 10" />
            </g>
            {Array.from({ length: 10 }, (_, i) => (
              <circle
                key={i}
                className={c.ember}
                cx={((i * 17) % 65) - 32}
                cy="13"
                r={i % 3 === 0 ? 1.1 : 0.65}
                fill="#ffe7ad"
                style={{
                  animationDelay: -i * 0.49 + 's',
                  animationDuration: 2.4 + (i % 4) * 0.44 + 's',
                }}
              />
            ))}
            {spark > 0 && (
              <g key={spark} className={c.burst} fill="#ffffec">
                <ellipse cy="30" rx="10" ry="2" fill="none" stroke="#ffe0a6" strokeWidth=".6" />
                {Array.from({ length: 16 }, (_, i) => (
                  <g key={i} transform={'rotate(' + i * 22.5 + ')'}>
                    <path
                      d="M0 -4 Q0 0 3 0 Q0 0 0 4 Q0 0 -3 0 Q0 0 0 -4"
                      style={{ animationDelay: (i % 3) * 65 + 'ms' }}
                    />
                  </g>
                ))}
              </g>
            )}
          </svg>
        </span>
      </button>
      <div className={c.identity}>
        <h2>{worker.name}</h2>
        <Online w={worker} />
      </div>
    </div>
  )
}
