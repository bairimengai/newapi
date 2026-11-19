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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { formatNumber, formatPercent, formatTimestamp } from '@/lib/format'

import { readManager, type TraceQuery } from '../api'

type Analytics = {
  requests: number
  attempts: number
  first_assignments: number
  start_time: number
  end_time: number
  request_statuses: { status: string; count: number }[]
  coverage: {
    attempts_complete: boolean
    expired_details: number
    unindexed_requests: number
    unknown_usage_attempts: number
  }
  latencies: Record<
    string,
    {
      samples: number
      p50_ms: number | null
      p95_ms: number | null
      p99_ms: number | null
    }
  >
  channels: {
    channel_id: number
    first_assignments: number
    first_assignment_share: number
    attempts: number
    attempt_share: number
    successful_attempts: number
    failed_attempts: number
    unknown_usage_attempts: number
    upstream_input_tokens: number
    upstream_output_tokens: number
  }[]
}
export function AnalyticsPanel({
  filters,
  onChannel,
}: {
  filters: TraceQuery
  onChannel: (id: number) => void
}) {
  const { t } = useTranslation()
  const [now] = useState(() => Math.floor(Date.now() / 1000))
  const params = {
    ...filters,
    start_time: filters.start_time ?? now - 86400,
    end_time: filters.end_time ?? now,
  }
  const query = useQuery({
    queryKey: ['line-manager', 'analytics', params],
    queryFn: () => readManager<Analytics>('/analytics', params),
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        description={t(
          'Statistics require a time range of at most 31 days. Check the filters and retry.'
        )}
        onRetry={() => {
          void query.refetch()
        }}
      />
    )
  }
  const data = query.data
  if (!data) return null
  const pct = (n: number) => formatPercent(n * 100)
  return (
    <section className='space-y-4 rounded-lg border p-4'>
      <div className='flex flex-wrap justify-between gap-3'>
        <h3 className='font-medium'>{t('Request and attempt statistics')}</h3>
        <Button
          variant='outline'
          onClick={() => {
            void query.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      <p className='text-muted-foreground text-xs'>
        {formatTimestamp(data.start_time)} — {formatTimestamp(data.end_time)} ·{' '}
        {t(
          'Uses applied filters; defaults to the past 24 hours. All attempts in matched requests are counted. Recovery probes are excluded.'
        )}
      </p>
      <div className='grid gap-3 sm:grid-cols-3'>
        <p>
          {t('Requests')}: {formatNumber(data.requests)}
        </p>
        <p>
          {t('Attempts')}: {formatNumber(data.attempts)}
        </p>
        <p>
          {t('First assignments')}: {formatNumber(data.first_assignments)}
        </p>
      </div>
      <div className='flex flex-wrap gap-3 text-sm'>
        {data.request_statuses.map((row) => (
          <p key={row.status}>
            {t(row.status)}: {formatNumber(row.count)}
          </p>
        ))}
      </div>
      {!data.coverage.attempts_complete && (
        <p role='status' className='text-sm'>
          {t(
            'Attempt statistics are incomplete because some details expired or indexing is pending.'
          )}{' '}
          {formatNumber(data.coverage.expired_details)} /{' '}
          {formatNumber(data.coverage.unindexed_requests)}
        </p>
      )}
      <p className='text-muted-foreground text-sm'>
        {t('Unknown usage attempts')}:{' '}
        {formatNumber(data.coverage.unknown_usage_attempts)} ·{' '}
        {t(
          'Native fees are available per request; aggregate fees are not yet linked.'
        )}
      </p>
      <StaticDataTable
        data={Object.entries(data.latencies).map(([name, value]) => ({
          name,
          ...value,
        }))}
        getRowKey={(row) => row.name}
        columns={[
          { id: 'metric', header: t('Latency'), cell: (row) => t(row.name) },
          {
            id: 'count',
            header: t('Samples'),
            cell: (row) => formatNumber(row.samples),
          },
          ...(['p50_ms', 'p95_ms', 'p99_ms'] as const).map((key) => ({
            id: key,
            header: `${key.replace('_ms', '').toUpperCase()} (ms)`,
            cell: (row: {
              p50_ms: number | null
              p95_ms: number | null
              p99_ms: number | null
            }) => (row[key] == null ? '—' : formatNumber(row[key])),
          })),
        ]}
      />
      <p className='text-muted-foreground text-xs'>
        {t(
          'Percentiles use the complete selected SQL population and nearest rank. Non-streaming first text is excluded.'
        )}
      </p>
      <StaticDataTable
        data={data.channels}
        getRowKey={(row) => String(row.channel_id)}
        columns={[
          {
            id: 'channel',
            header: t('Channel'),
            cell: (row) => (
              <Button variant='link' onClick={() => onChannel(row.channel_id)}>
                #{row.channel_id}
              </Button>
            ),
          },
          {
            id: 'first',
            header: t('First assignment share'),
            cell: (row) =>
              `${formatNumber(row.first_assignments)} / ${pct(row.first_assignment_share)}`,
          },
          {
            id: 'attempt',
            header: t('Attempt share'),
            cell: (row) =>
              `${formatNumber(row.attempts)} / ${pct(row.attempt_share)}`,
          },
          {
            id: 'result',
            header: t('Success / failure'),
            cell: (row) =>
              `${formatNumber(row.successful_attempts)} / ${formatNumber(row.failed_attempts)}`,
          },
          {
            id: 'usage',
            header: t('Reported input / output tokens'),
            cell: (row) =>
              `${formatNumber(row.upstream_input_tokens)} / ${formatNumber(row.upstream_output_tokens)}`,
          },
        ]}
      />
    </section>
  )
}
