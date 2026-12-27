import { cn } from '@/lib/utils'

/**
 * A word-sized trend line: the shape of a short series next to its figure, in a table cell. It is drawn as plain SVG
 * (a chart library per row would be a canvas per row) and carries no axis, so it says "rising, flat, one spike", never
 * a value: the figure beside it is the number, and `label` is what a screen reader hears.
 *
 * The line is scaled to its own maximum, so two rows' sparklines compare by shape, not by height. A series of zeros is
 * a flat line on the baseline rather than nothing, because "it moved no traffic" is an answer.
 */
export function Sparkline({ values, label, width = 72, height = 20, className }: {
  values: readonly number[]
  label: string
  width?: number
  height?: number
  className?: string
}) {
  const pad = 1.5
  const max = Math.max(...values, 0)
  const n = values.length
  const x = (i: number) => (n <= 1 ? width / 2 : pad + (i * (width - 2 * pad)) / (n - 1))
  const y = (v: number) => (max <= 0 ? height - pad : height - pad - (v / max) * (height - 2 * pad))
  const points = values.map((v, i) => `${x(i).toFixed(1)},${y(v).toFixed(1)}`)
  const line = n === 1 ? `${pad},${y(values[0]).toFixed(1)} ${width - pad},${y(values[0]).toFixed(1)}` : points.join(' ')
  return (
    <svg role="img" aria-label={label} width={width} height={height} viewBox={`0 0 ${width} ${height}`}
      className={cn('shrink-0 text-[var(--series-1,currentColor)]', className)}>
      {n > 1 && <polygon points={`${x(0).toFixed(1)},${height - pad} ${points.join(' ')} ${x(n - 1).toFixed(1)},${height - pad}`} fill="currentColor" opacity="0.14" />}
      {n > 0 && <polyline points={line} fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />}
    </svg>
  )
}
