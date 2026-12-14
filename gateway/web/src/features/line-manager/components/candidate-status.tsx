import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { diagnosticLabel } from '../diagnostic-label'
import type {
  CandidateEdit,
  Config,
  HealthState,
  NativeChannel,
} from '../types'

export type CandidateStatusDraft = {
  healthDraft: Record<string, CandidateEdit>
  onHealthEdit: (key: string, edit?: CandidateEdit) => void
}

export function CandidateStatus(
  props: CandidateStatusDraft & {
    published: Config
    states?: HealthState[]
    lineID: string
    alias: string
    channelID: number
    model: string
    enabled: boolean
    native?: NativeChannel
  }
) {
  const { t } = useTranslation()
  const { lineID, alias, channelID, model, published, states } = props
  const key = JSON.stringify([lineID, alias, channelID, model])
  const line = published.routing.lines.find((l) => l.id === lineID)
  const pool = line?.pools.find((p) => p.alias === alias)
  const channel = pool?.channels.find((c) => c.id === channelID)
  const saved = channel?.models.find((m) => m.name === model)
  const scoped = published.policies?.enabled
  const applicable =
    states?.filter((s) => {
      if (s.scope?.startsWith('route_')) {
        if (!scoped || s.line_id !== lineID) return false
        if (s.scope === 'route_line') return true
        if (s.alias !== alias) return false
        return (
          s.scope === 'route_alias' ||
          (s.scope === 'route_candidate' &&
            s.channel_id === channelID &&
            s.model === model)
        )
      }
      return (
        (!scoped || !!published.policies?.shared) &&
        s.channel_id === channelID &&
        (!s.model || s.model === model)
      )
    }) ?? []
  const own = applicable.find((s) => s.scope === 'route_candidate')
  const blocking =
    applicable.find((s) => s.status === 'disabled') ??
    applicable.find((s) => s.status === 'deprioritized')
  const active = blocking ?? own
  let status = active?.status ?? 'available'
  if (status === 'disabled') {
    status = active?.auto_disabled
      ? 'Automatically disabled'
      : 'Manually disabled'
  }
  if (!states) status = 'Health unavailable'
  if (!saved) status = 'Unpublished candidate'
  else if (!line?.enabled || !channel?.enabled || !saved.enabled) {
    status = 'Disabled in configuration'
  }
  if (props.native?.status !== 1) status = 'Native channel unavailable'
  const draft = props.healthDraft[key]
  const current = own?.status ?? 'available'
  return (
    <div className='flex flex-wrap items-center gap-1.5 text-xs'>
      <Badge
        variant={active?.status === 'disabled' ? 'destructive' : 'outline'}
        title={active?.reason && diagnosticLabel(t, active.reason)}
      >
        {t(status)}
        {states &&
          saved &&
          blocking &&
          blocking !== own &&
          ` · ${t(blocking.scope || 'model')}`}
      </Badge>
      {scoped && saved && states && (
        <NativeSelect
          aria-label={`${t('Model health status')} #${channelID} / ${model}`}
          value={draft?.status ?? current}
          disabled={!props.enabled || props.native?.status !== 1}
          onChange={(e) => {
            const status = e.target.value as CandidateEdit['status']
            props.onHealthEdit(
              key,
              status === current
                ? undefined
                : {
                    scope: 'route_candidate',
                    line_id: lineID,
                    alias,
                    channel_id: channelID,
                    model,
                    epoch: own?.epoch ?? 0,
                    status,
                  }
            )
          }}
        >
          {current === 'forced' && (
            <NativeSelectOption value='forced' disabled>
              {t('forced')}
            </NativeSelectOption>
          )}
          {(['available', 'deprioritized', 'disabled'] as const).map((v) => (
            <NativeSelectOption key={v} value={v}>
              {t(v)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
      {draft && <span>{t('Unpublished changes')}</span>}
    </div>
  )
}
