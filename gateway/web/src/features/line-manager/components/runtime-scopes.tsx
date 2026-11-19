/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useTranslation } from 'react-i18next'

import { formatNumber } from '@/lib/format'

export type ExecutionStatus = {
  node?: string
  admission_scope?: 'node' | 'cluster'
  admission_available?: boolean
  limited_channel_inflight: number | null
  channel_queued: number | null
  admission_rejections: number
  selections: number
}
export function ExecutionStatusPanel(props: { data: ExecutionStatus }) {
  const { t } = useTranslation()
  const shared = props.data.admission_scope === 'cluster'
  const unavailable = props.data.admission_available === false
  return (
    <section className='space-y-3 rounded-lg border p-4 text-sm'>
      <h3 className='font-medium'>
        {t('Request admission and process counters')}
      </h3>
      <p>
        {shared ? t('Shared cluster admission') : t('Current node admission')}
      </p>
      {unavailable && (
        <p role='alert'>
          {t(
            'Shared admission unavailable; concurrency and queue sizes are unknown.'
          )}
        </p>
      )}
      <section
        aria-label={t('Admission counts')}
        className='grid gap-3 sm:grid-cols-2'
      >
        <p>
          {t('Limited channel inflight')}:{' '}
          {unavailable || props.data.limited_channel_inflight == null
            ? t('Unknown')
            : formatNumber(props.data.limited_channel_inflight)}
        </p>
        <p>
          {t('Channel queued')}:{' '}
          {unavailable || props.data.channel_queued == null
            ? t('Unknown')
            : formatNumber(props.data.channel_queued)}
        </p>
      </section>
      {props.data.node && (
        <p className='break-all'>
          {t('Current node')}: <span>{props.data.node}</span>
        </p>
      )}
      <p className='text-muted-foreground'>
        {t(
          'Selection and rejection counters apply to this process since startup.'
        )}
      </p>
      <div className='grid gap-3 sm:grid-cols-2'>
        <p>
          {t('Route selections')}: {formatNumber(props.data.selections)}
        </p>
        <p>
          {t('Admission rejections')}:{' '}
          {formatNumber(props.data.admission_rejections)}
        </p>
      </div>
    </section>
  )
}
export function SpoolScopeNote(props: { enabled: boolean; node?: string }) {
  const { t } = useTranslation()
  return (
    <div className='text-muted-foreground space-y-1 text-sm'>
      <p>
        {t(
          'Diagnostic files and counters belong to this node, not the whole cluster.'
        )}
      </p>
      {props.node && (
        <p className='break-all'>
          {t('Current node')}: {props.node}
        </p>
      )}
      <p>
        {props.enabled
          ? t(
              'Pending files and counters survive restart. Quarantined records preserve failed evidence for inspection and controlled retry.'
            )
          : t(
              'Durable spool is disabled; counters reset when this process restarts.'
            )}
      </p>
    </div>
  )
}
