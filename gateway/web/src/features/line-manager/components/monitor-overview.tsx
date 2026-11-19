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
import { useQuery, type UseQueryResult } from '@tanstack/react-query'
import { Activity, ChevronRight, RadioTower } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { getStates, readManager } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import type { NativeChannel, Page, Trace } from '../types'
import { TraceDetail } from './trace-panel'

export function MonitorOverview(props: {
  channels: UseQueryResult<NativeChannel[]>
  onHealth: () => void
  onRotation: () => void
  onExceptions: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [selected, setSelected] = useState<string | null>(null)
  const states = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    refetchInterval: 30000,
  })
  const recent = useQuery({
    queryKey: ['line-manager', 'overview', 'recent-anomalies'],
    queryFn: () =>
      readManager<Page<Trace>>('/traces', {
        anomalies: true,
        start_time: Math.floor(Date.now() / 1000) - 86400,
        page: 1,
        page_size: 3,
      }),
    refetchInterval: 30000,
  })
  const channels = props.channels.data ?? []
  const names = new Map(channels.map((c) => [c.id, c.name]))
  const disabled = channels.filter((c) => c.status !== 1)
  const disabledIDs = new Set(disabled.map((c) => c.id))
  // A model penalty is scoped. Do not present a working sibling model as disabled.
  const penalties = (states.data ?? []).filter(
    (s) =>
      !disabledIDs.has(s.channel_id) &&
      (s.status === 'disabled' || s.status === 'deprioritized')
  )
  const attention = [
    ...penalties.map((s) => ({
      id: s.key,
      label:
        [
          s.line_id,
          s.alias,
          names.get(s.channel_id) || (s.channel_id ? `#${s.channel_id}` : ''),
          s.model,
        ]
          .filter(Boolean)
          .join(' / ') || s.key,
      state: t(s.status),
      reason: s.reason ? diagnosticLabel(t, s.reason) : '',
    })),
    ...disabled.map((c) => ({
      id: `native:${c.id}`,
      label: c.name || `#${c.id}`,
      state: t('Disabled'),
      reason: '',
    })),
  ]
  return (
    <div className='space-y-4'>
      <div className='grid items-start gap-4 lg:grid-cols-2'>
        <section
          className='bg-card min-w-0 rounded-xl border'
          aria-labelledby='monitor-recent-title'
        >
          <div className='flex items-center gap-2 border-b px-4 py-3'>
            <Activity className='text-muted-foreground size-4' aria-hidden />
            <h2 id='monitor-recent-title' className='font-semibold'>
              {t('Exceptions in the last 24 hours')}
            </h2>
            {recent.isSuccess && (
              <Badge variant={recent.data.total ? 'secondary' : 'outline'}>
                {formatNumber(recent.data.total, locale)}
              </Badge>
            )}
          </div>
          {recent.isError ? (
            <ErrorState onRetry={() => void recent.refetch()} />
          ) : null}
          {recent.isPending && <LoadingState />}
          {recent.isSuccess && (
            <>
              {!recent.data.items?.length && (
                <p className='text-muted-foreground px-4 py-5'>
                  {t('No abnormal requests recorded in this period.')}
                </p>
              )}
              <ul className='divide-y'>
                {recent.data.items?.map((row) => (
                  <li key={row.id}>
                    <RecentException
                      row={row}
                      channels={names}
                      onOpen={() => setSelected(row.id)}
                    />
                  </li>
                ))}
              </ul>
            </>
          )}
          <div className='flex flex-wrap gap-2 border-t px-3 py-1'>
            <Button variant='ghost' size='sm' onClick={props.onExceptions}>
              {t('View exception log')}
              <ChevronRight />
            </Button>
            <Button variant='ghost' size='sm' onClick={props.onRotation}>
              {t('Rotation log')}
              <ChevronRight />
            </Button>
          </div>
        </section>
        <section
          className='bg-card min-w-0 rounded-xl border'
          aria-labelledby='monitor-health-title'
        >
          <div className='flex items-center gap-2 border-b px-4 py-3'>
            <RadioTower className='text-muted-foreground size-4' aria-hidden />
            <h2 id='monitor-health-title' className='font-semibold'>
              {t('Channel status')}
            </h2>
          </div>
          {(props.channels.isError || states.isError) && (
            <ErrorState
              onRetry={() => {
                void props.channels.refetch()
                void states.refetch()
              }}
            />
          )}
          {(props.channels.isPending || states.isPending) && <LoadingState />}
          {props.channels.isSuccess && states.isSuccess && (
            <div className='px-4 py-3'>
              <p className='text-sm'>
                {t('Native channels enabled: {{enabled}} of {{total}}', {
                  enabled: channels.length - disabled.length,
                  total: channels.length,
                })}
              </p>
              {!attention.length && (
                <p className='text-muted-foreground mt-2 text-sm'>
                  {channels.length
                    ? t('No disabled or deprioritized targets recorded.')
                    : t('No channels configured.')}
                </p>
              )}
              <ul className='mt-1 divide-y'>
                {attention.slice(0, 3).map((item) => (
                  <li key={item.id} className='py-2'>
                    <div className='flex items-center justify-between gap-2'>
                      <span className='min-w-0 text-sm font-medium break-all'>
                        {item.label}
                      </span>
                      <Badge variant='secondary'>{item.state}</Badge>
                    </div>
                    {item.reason && (
                      <p className='text-muted-foreground line-clamp-2 text-xs break-words'>
                        {item.reason}
                      </p>
                    )}
                  </li>
                ))}
              </ul>
              {attention.length > 3 && (
                <p className='text-muted-foreground text-xs'>
                  {t('{{count}} more targets', { count: attention.length - 3 })}
                </p>
              )}
            </div>
          )}
          <div className='border-t px-3 py-1'>
            <Button variant='ghost' size='sm' onClick={props.onHealth}>
              {t('View channel status')}
              <ChevronRight />
            </Button>
          </div>
        </section>
      </div>
      {selected && (
        <TraceDetail id={selected} onClose={() => setSelected(null)} />
      )}
    </div>
  )
}

function RecentException({
  row,
  channels,
  onOpen,
}: {
  row: Trace
  channels: Map<number, string>
  onOpen: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const detail = useQuery({
    queryKey: ['line-manager', 'trace', row.id],
    queryFn: () => readManager<Trace>(`/traces/${encodeURIComponent(row.id)}`),
    enabled: !row.details_expired && (row.failures_count > 0 || !row.success),
    staleTime: row.status === 'running' ? 0 : 300000,
    refetchInterval: row.status === 'running' ? 30000 : false,
  })
  const attempts = detail.data?.attempts ?? []
  const route: string[] = []
  for (const attempt of attempts) {
    const name =
      attempt.channel_name ||
      channels.get(attempt.channel_id) ||
      (attempt.channel_id ? `#${attempt.channel_id}` : '')
    if (name && name !== route.at(-1)) route.push(name)
  }
  const message =
    row.error || attempts.find((a) => !a.success && a.error)?.error
  function result() {
    if (row.status === 'running') return t('Running')
    if (row.status === 'interrupted') return t('Interrupted')
    if (row.status === 'cancelled') return t('Cancelled')
    if (row.status === 'unknown') return t('Unknown')
    if (!row.success) return t('Request failed')
    return row.attempts_count > 1
      ? t('Succeeded after retry')
      : t('Request succeeded')
  }
  return (
    <button
      type='button'
      className='hover:bg-muted/50 block w-full space-y-1 px-4 py-3 text-start focus-visible:ring-2'
      onClick={onOpen}
    >
      <span className='flex items-center justify-between gap-3'>
        <strong className='min-w-0 break-all'>
          {row.alias || row.line_id || t('Request')}
        </strong>
        <Badge variant={row.status === 'failed' ? 'destructive' : 'outline'}>
          {result()}
        </Badge>
      </span>
      {route.length > 0 && (
        <span className='block truncate text-sm' title={route.join(' → ')}>
          {route.join(' → ')}
        </span>
      )}
      {message && (
        <span className='line-clamp-2 text-sm break-words'>{message}</span>
      )}
      <span className='text-muted-foreground flex items-center gap-1 text-xs'>
        {formatTimestamp(row.created_at)} · {t('Attempts')}{' '}
        {formatNumber(row.attempts_count, locale)}
        <ChevronRight className='ms-auto size-4' aria-hidden />
      </span>
    </button>
  )
}
