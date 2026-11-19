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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { readManager } from '../api'
import type { Trace } from '../types'

export function AttemptModels(props: {
  row: Trace
  channels?: Map<number, string>
  showError?: boolean
}) {
  const { t } = useTranslation()
  const row = props.row
  const detail = useQuery({
    queryKey: ['line-manager', 'trace', row.id],
    queryFn: () => readManager<Trace>(`/traces/${encodeURIComponent(row.id)}`),
    enabled: !row.details_expired && row.attempts_count > 0,
    staleTime: row.status === 'running' ? 0 : 300000,
    refetchInterval: row.status === 'running' ? 30000 : false,
  })
  const attempts = detail.data?.attempts ?? props.row.attempts ?? []
  const message =
    row.error || attempts.find((a) => !a.success && a.error)?.error
  let missing = t('Not recorded')
  if (props.row.details_expired) missing = t('Attempt details expired')
  else if (detail.isFetching) missing = t('Loading...')
  else if (detail.isError) missing = t('Could not load attempt details')
  return (
    <span className='block space-y-1 text-sm'>
      <span className='text-muted-foreground block text-xs'>
        {t('Upstream request model')}
      </span>
      {attempts.length === 0 || props.row.details_expired ? (
        <span>{missing}</span>
      ) : (
        attempts.map((a) => (
          <span
            key={a.number}
            className='flex flex-wrap items-baseline gap-x-2'
          >
            <span className='font-mono font-medium break-all'>
              {a.model || t('Not recorded')}
            </span>
            <span className='text-muted-foreground break-all'>
              #{a.number} ·{' '}
              {a.channel_name ||
                props.channels?.get(a.channel_id) ||
                `#${a.channel_id}`}
            </span>
          </span>
        ))
      )}
      {props.showError && message && (
        <span className='line-clamp-2 break-words'>{message}</span>
      )}
    </span>
  )
}
