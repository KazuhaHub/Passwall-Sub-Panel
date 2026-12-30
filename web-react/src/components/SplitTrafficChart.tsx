import { useEffect, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import * as echarts from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import type { TrafficHistoryItem } from '@/api/traffic'
import { EmptyState } from '@/components/feedback/EmptyState'
import { ChartLegend, useHiddenSeries } from '@/components/common/ChartLegend'
import { useChartTokens } from '@/hooks/useChartTokens'
import { chartBase, dashOf, lineSeries, tooltipFrame, tooltipHtml, withAlpha } from '@/lib/chartKit'
import { bytesToHuman } from '@/utils/trafficBytes'

echarts.use([LineChart, GridComponent, TooltipComponent, LegendComponent, CanvasRenderer])

export interface SplitSeries {
  name: string
  items: TrafficHistoryItem[]
}

/**
 * Traffic over time split into its parts, stacked: each band is one series' total per bucket and the top edge is
 * their sum, so the picture answers both "how much" and "whose". Series come ordered busiest first and are stacked in
 * that order, so the largest band sits on the baseline where its shape reads best.
 *
 * It follows TrafficChart in everything a canvas cannot say by itself: a line pattern per series as well as a colour,
 * a role="img" with a one-sentence summary, and the same numbers as a table under a disclosure. Hiding a series in the
 * legend takes its band out of the stack, which is how one reads "everything except the biggest".
 */
export default function SplitTrafficChart({ series, height = 360 }: { series: SplitSeries[]; height?: number }) {
  const { t } = useTranslation('common')
  const tk = useChartTokens()
  const { hidden, toggle } = useHiddenSeries()
  const ref = useRef<HTMLDivElement | null>(null)
  const chartRef = useRef<echarts.ECharts | null>(null)
  const dates = useMemo(() => series[0]?.items.map(i => i.date) ?? [], [series])
  const empty = series.length === 0 || dates.length === 0

  useEffect(() => {
    if (empty || !ref.current) return
    const el = ref.current
    const chart = echarts.init(el, null, { renderer: 'canvas' })
    chartRef.current = chart
    const observer = typeof ResizeObserver === 'function' ? new ResizeObserver(() => chart.resize()) : null
    observer?.observe(el)
    const onResize = () => chart.resize()
    window.addEventListener('resize', onResize)
    return () => {
      observer?.disconnect()
      window.removeEventListener('resize', onResize)
      chart.dispose()
      chartRef.current = null
    }
  }, [empty])

  const names = useMemo(() => series.map(s => s.name), [series])

  useEffect(() => {
    const chart = chartRef.current
    if (!chart || empty) return
    const base = chartBase(tk, names, hidden)
    chart.setOption({
      ...base,
      tooltip: {
        ...tooltipFrame(tk),
        formatter: (raw: unknown) => {
          const list = raw as { axisValueLabel?: string; seriesName: string; value: number | string }[]
          if (!Array.isArray(list) || !list.length) return ''
          const sum = list.reduce((n, p) => n + Number(p.value), 0)
          // The heading carries the sum of what is shown: with a band hidden, that is the sum without it.
          return tooltipHtml(`${list[0].axisValueLabel ?? ''} · ${bytesToHuman(sum)}`, list.map(p => ({
            name: p.seriesName, value: bytesToHuman(Number(p.value)),
            color: tk.series[names.indexOf(p.seriesName) % tk.series.length], dash: dashOf(names.indexOf(p.seriesName)),
          })), tk)
        },
      },
      grid: { left: 64, right: 24, top: 16, bottom: 32 },
      xAxis: { ...base.xAxis, type: 'category', data: dates },
      yAxis: { ...base.yAxis, type: 'value', axisLabel: { ...base.yAxis.axisLabel, formatter: (v: number) => bytesToHuman(v) } },
      // A flat fill, not the gradient of an unstacked line: a band that faded to nothing at its lower edge would
      // read as a gap between it and the band below.
      series: series.map((s, i) => lineSeries(i, tk, {
        name: s.name, data: s.items.map(it => it.total_bytes), stack: 'split',
        areaStyle: { color: withAlpha(tk.series[i % tk.series.length], 0.32), opacity: 1 },
      })),
    }, true)
  }, [series, dates, tk, names, empty, hidden])

  if (empty) return <EmptyState compact title={t('traffic_chart.empty')} className="min-h-40" />

  const total = series.reduce((sum, s) => sum + s.items.reduce((n, i) => n + i.total_bytes, 0), 0)
  const summary = t('traffic_chart.split_aria', { from: dates[0], to: dates[dates.length - 1], total: bytesToHuman(total), count: series.length })

  return (
    <div>
      <ChartLegend className="mb-1" hidden={hidden} onToggle={toggle}
        items={names.map((name, i) => ({ name, color: tk.series[i % tk.series.length], dash: dashOf(i) }))} />
      <div ref={ref} role="img" aria-label={summary} style={{ width: '100%', height }} />
      <details className="mt-2 text-sm">
        <summary className="inline-flex min-h-8 cursor-pointer items-center rounded text-muted-foreground outline-none select-none hover:text-foreground focus-visible:ring-3 focus-visible:ring-ring/50">
          {t('traffic_chart.table')}
        </summary>
        <div className="mt-2 max-h-72 overflow-auto rounded-lg border">
          <table className="w-full text-sm tabular-nums">
            <caption className="sr-only">{summary}</caption>
            <thead className="sticky top-0 bg-muted text-left text-xs text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-1.5 font-medium">{t('traffic_chart.col_date')}</th>
                {names.map(n => <th key={n} scope="col" className="px-3 py-1.5 text-right font-medium whitespace-nowrap">{n}</th>)}
                <th scope="col" className="px-3 py-1.5 text-right font-medium whitespace-nowrap">{t('traffic_chart.total')}</th>
              </tr>
            </thead>
            <tbody>
              {dates.map((date, row) => (
                <tr key={date} className="border-t">
                  <th scope="row" className="px-3 py-1.5 text-left font-normal whitespace-nowrap">{date}</th>
                  {series.map(s => <td key={s.name} className="px-3 py-1.5 text-right">{bytesToHuman(s.items[row]?.total_bytes ?? 0)}</td>)}
                  <td className="px-3 py-1.5 text-right">{bytesToHuman(series.reduce((n, s) => n + (s.items[row]?.total_bytes ?? 0), 0))}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  )
}
