import { useTranslation } from 'react-i18next'

import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { targetKey } from '../mixed-pool'
import type { Pool, MixTarget } from '../types'
import type { MixTraffic } from '../use-mix-traffic'

export function NumberField(props: {
  label: string
  value: number
  onChange: (v: number) => void
  limit?: boolean
}) {
  return (
    <label className='flex items-center gap-1 text-xs'>
      {props.label}
      <Input
        className='w-20'
        type='number'
        min={props.limit ? 0 : 1}
        max={props.limit ? 10000 : 1000000000}
        step={1}
        value={props.value || ''}
        placeholder={props.limit ? '0' : undefined}
        onChange={(e) => props.onChange(Number(e.target.value))}
      />
    </label>
  )
}
export function ModelCapacity({
  pool,
  target: m,
  data,
  onChange,
}: {
  pool: Pool
  target: MixTarget
  data?: MixTraffic
  onChange: (p: Pool) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  const channel = pool.channels.find((c) => c.id === m.channel_id)
  const model = channel?.models.find((v) => v.name === m.model)
  const live = data?.models?.find((v) => targetKey(v) === targetKey(m))
  const usage = live
    ? `${formatNumber(live.inflight, locale)} / ${live.effective_limit ? formatNumber(live.effective_limit, locale) : '∞'}`
    : '—'

  return (
    <div className='flex flex-wrap items-center gap-3'>
      <span className='text-xs'>
        {t('In flight')} {usage}
      </span>
      <NumberField
        limit
        label={t('Model concurrency limit (0 inherits channel)')}
        value={model?.max_inflight ?? 0}
        onChange={(v) =>
          onChange({
            ...pool,
            channels: pool.channels.map((c) =>
              c !== channel
                ? c
                : {
                    ...c,
                    models: c.models.map((x) =>
                      x === model ? { ...x, max_inflight: v } : x
                    ),
                  }
            ),
          })
        }
      />
    </div>
  )
}
