import { useEffect, useId, useMemo, useState } from 'react'
import { Combobox, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import { buildTzOptions, isKnownTz } from './tz'
import { useAdminT } from './useAdminT'

/**
 * The time zone the trend is bucketed in, picked from the browser's zone list by typing part of a name.
 * Not a text box with a `<datalist>`: the browser filters those suggestions by the text in the box, and
 * this box always holds a zone, so its list only ever offered the zone already chosen.
 * The URL (and so the chart request) changes on a pick, never per keystroke; leaving the box without
 * picking puts the current zone back.
 */
export function TzField({ value, panelTz, onCommit }: { value: string; panelTz: string; onCommit: (tz: string) => void }) {
  const t = useAdminT()
  const id = useId()
  const errorId = `${id}-error`
  // The text is held here because the combobox only puts the chosen zone back when an open list closes: text
  // deleted with the list closed (or cleared with Escape) would stay blank over a chart still using the zone.
  const [text, setText] = useState(value)
  const [open, setOpen] = useState(false)
  useEffect(() => { setText(value) }, [value])
  // Kept stable while typing: the combobox puts the chosen zone back in the box whenever its items change.
  const zones = useMemo(() => {
    const list = buildTzOptions(panelTz)
    // A link may carry a name the browser does not list (US/Pacific): keep it on offer rather than show an empty box.
    return value === '' || list.includes(value) ? list : [value, ...list]
  }, [panelTz, value])
  const invalid = !isKnownTz(value)

  return (
    <div className="min-w-0">
      <Label htmlFor={id} className="mb-1.5">{t('traffic.trend.timezone')}</Label>
      <Combobox
        items={zones}
        value={value || null}
        onValueChange={(z: string | null) => { if (z && z !== value) onCommit(z) }}
        inputValue={text}
        onInputValueChange={setText}
        open={open}
        onOpenChange={setOpen}
        autoHighlight
      >
        <ComboboxInput
          id={id}
          className="w-full sm:w-56"
          spellCheck={false}
          aria-invalid={invalid || undefined}
          aria-describedby={invalid ? errorId : undefined}
          onBlur={() => { if (!open) setText(value) }}
        />
        <ComboboxContent>
          <ComboboxEmpty>{t('traffic.trend.timezone_unknown')}</ComboboxEmpty>
          <ComboboxList>{(z: string) => <ComboboxItem key={z} value={z}>{z}</ComboboxItem>}</ComboboxList>
        </ComboboxContent>
      </Combobox>
      {invalid && <p id={errorId} role="alert" className="mt-1 text-xs text-destructive">{t('traffic.trend.timezone_unknown')}</p>}
    </div>
  )
}
