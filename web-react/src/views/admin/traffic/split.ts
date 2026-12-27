/**
 * How many series the split trend names: the chart palette has eight colours, so seven named series and "other".
 * Here rather than in the chart's module so the page does not pull ECharts in to read a number.
 */
export const SPLIT_SERIES = 7

/**
 * The names the split chart draws its series under, one per series and all different. The chart, its legend and its
 * tooltip identify a series by name (that is how ECharts toggles one), and node names are not unique: two nodes of one
 * name would share a legend entry, a colour and a toggle. A repeated name gets its server's name, and its id if that
 * does not settle it; `reserved` is the remainder series' own name, which no named series may take.
 */
export function uniqueSeriesNames(series: readonly { id: number; name: string; panel_name?: string }[], reserved: string): string[] {
  const count = (names: readonly string[]) => names.reduce((m, n) => m.set(n, (m.get(n) ?? 0) + 1), new Map<string, number>([[reserved, 1]]))
  let names = series.map(s => s.name)
  let seen = count(names)
  names = names.map((n, i) => (seen.get(n)! > 1 && series[i].panel_name ? `${n} · ${series[i].panel_name}` : n))
  seen = count(names)
  return names.map((n, i) => (seen.get(n)! > 1 ? `${n} #${series[i].id}` : n))
}
