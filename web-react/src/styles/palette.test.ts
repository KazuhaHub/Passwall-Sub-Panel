import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// THE BASE PALETTE IS SOFT, NOT BLACK ON WHITE. Pure greys with near-black text and black
// controls were tiring to look at all day, so the neutrals carry a slight cool tint, body text
// stops well short of the 21:1 of black on white, and the solid controls (primary button, switch,
// checkbox) take the accent colour. These tests hold both ends: soft, and still readable (WCAG AA).

const css = readFileSync(fileURLToPath(new URL('./ui.css', import.meta.url)), 'utf8')

function block(head: string): Record<string, string> {
  const start = css.indexOf(`\n${head} {\n    --background`)
  if (start < 0) throw new Error(`no palette block for ${head}`)
  const body = css.slice(start, css.indexOf('\n}', start))
  return Object.fromEntries([...body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)].map(m => [m[1], m[2].trim()]))
}

function parse(value: string) {
  const m = /^oklch\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)\s*\)$/.exec(value)
  if (!m) throw new Error(`not an opaque oklch colour: ${value}`)
  const [L, C, h] = [Number(m[1]), Number(m[2]), (Number(m[3]) * Math.PI) / 180]
  const [a, b] = [C * Math.cos(h), C * Math.sin(h)]
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const mm = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3
  const [r, g, bl] = [
    4.0767416621 * l - 3.3077115913 * mm + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * mm - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * mm + 1.707614701 * s,
  ].map(v => Math.min(1, Math.max(0, v)))
  return { chroma: C, lum: 0.2126 * r + 0.7152 * g + 0.0722 * bl }
}

/** sRGB hex to OKLCH, for the brand presets (written as hex in the stylesheet). */
function hexToOklch(hex: string): [number, number, number] {
  const [r, g, b] = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map(v => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b)
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  const a = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s
  const bb = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, Math.hypot(a, bb), (Math.atan2(bb, a) * 180) / Math.PI]
}
const lumOf = ([L, C, h]: readonly number[]) => parse(`oklch(${L} ${C.toFixed(6)} ${((h + 360) % 360).toFixed(4)})`).lum

describe('the label on a solid accent control', () => {
  const presets = [...css.matchAll(/^(:root|\.dark)\[data-brand="(\w+)"\]\s*\{\s*--brand:\s*(#[0-9a-f]{6});.*--brand-foreground:\s*(#[0-9a-f]{6})/gm)]
  // The hover fill is opaque: a translucent one let the page through and dropped white labels below AA.
  const black = Number(/--primary-hover:\s*color-mix\(in oklch, var\(--primary\), black (\d+)%\)/.exec(css)?.[1]) / 100

  it('covers all six presets in both themes', () => expect(presets).toHaveLength(12))

  it.each(presets.map(m => [m[1], m[2], m[3], m[4]]))('%s %s reads at 4.5:1 at rest and on hover', (_theme, _name, fill, label) => {
    const [L, C, h] = hexToOklch(fill)
    const text = lumOf(hexToOklch(label))
    for (const k of [1, 1 - black]) {
      const [hi, lo] = [lumOf([L * k, C * k, h]), text].sort((x, y) => y - x)
      expect((hi + 0.05) / (lo + 0.05)).toBeGreaterThanOrEqual(4.5)
    }
  })
})

describe.each([[':root', 'light'], ['.dark', 'dark']])('%s palette (%s)', head => {
  const vars = block(head)
  const ratio = (a: string, b: string) => {
    const [hi, lo] = [parse(vars[a]).lum, parse(vars[b]).lum].sort((x, y) => y - x)
    return (hi + 0.05) / (lo + 0.05)
  }

  it.each(['--background', '--foreground', '--muted', '--muted-foreground', '--accent', '--secondary', '--input', '--sidebar'])(
    '%s is tinted, not a pure grey', name => {
      expect(parse(vars[name]).chroma).toBeGreaterThan(0)
    })

  it.each(['--background', '--card'])('body text on %s is readable without being black on white', surface => {
    expect(ratio('--foreground', surface)).toBeGreaterThanOrEqual(7)
    expect(ratio('--foreground', surface)).toBeLessThanOrEqual(15.5)
  })

  it.each(['--background', '--card', '--muted', '--sidebar'])('secondary text reads at 4.5:1 on %s', surface => {
    expect(ratio('--muted-foreground', surface)).toBeGreaterThanOrEqual(4.5)
  })

  it.each(['--background', '--card'])('the edge of a field reads at 3:1 on %s', surface => {
    expect(ratio('--input', surface)).toBeGreaterThanOrEqual(3)
  })

  it('solid controls take the accent colour', () => {
    expect(vars['--primary']).toBe('var(--brand)')
    expect(vars['--primary-foreground']).toBe('var(--brand-foreground)')
  })
})
