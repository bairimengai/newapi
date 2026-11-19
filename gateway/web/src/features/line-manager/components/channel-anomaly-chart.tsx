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

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatPercent } from '@/lib/format'

import { readManager } from '../api'
import type { NativeChannel } from '../types'
import type { Analytics } from './analytics-panel'

export function ChannelAnomalyChart({
  channels,
}: {
  channels: NativeChannel[]
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [expanded, setExpanded] = useState(false)
  const query = useQuery({
    queryKey: ['line-manager', 'channel-outcomes', 'last-24h'],
    queryFn: () => {
      const end = Math.floor(Date.now() / 1000)
      return readManager<Pick<Analytics, 'channels' | 'coverage'>>(
        '/analytics',
        { start_time: end - 86400, end_time: end }
      )
    },
    staleTime: 60000,
    refetchInterval: 300000,
  })
  const stats = new Map(query.data?.channels.map((c) => [c.channel_id, c]))
  const names = new Map(channels.map((c) => [c.id, c.name]))
  const rows = Array.from(new Set([...stats.keys(), ...names.keys()]), (id) => {
    const ch = stats.get(id)
    const total = ch?.attempts ?? 0
    const failed = ch?.failed_attempts ?? 0
    const success = ch?.successful_attempts ?? 0
    return {
      id,
      name: names.get(id) || `#${id}`,
      total,
      failed,
      reasons: ch?.failure_reasons ?? [],
      success,
      deliveredQualityFailures: ch?.delivered_quality_failures ?? 0,
      other: total - failed - success,
      rate: total ? failed / total : 0,
    }
  }).sort(
    (a, b) =>
      b.failed - a.failed || b.rate - a.rate || b.total - a.total || a.id - b.id
  )
  return (
    <section
      aria-labelledby='channel-outcomes-title'
      className='bg-card min-w-0 rounded-xl border'
    >
      <div className='space-y-1 border-b px-4 py-3'>
        <h2 className='font-semibold' id='channel-outcomes-title'>
          {t('Channel anomalies in the last 24 hours')}
        </h2>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Each retry counts toward the channel that handled it. Recovery probes are excluded.'
          )}
        </p>
      </div>
      {query.isPending && <LoadingState />}
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isSuccess && (
        <div className='space-y-3 px-4 py-3'>
          {!query.data.coverage.attempts_complete && (
            <p className='text-sm'>
              {t(
                'Some attempt details are unavailable. Only recorded attempts are shown.'
              )}
            </p>
          )}
          {rows.length === 0 && (
            <p className='text-muted-foreground text-sm'>
              {t('No channel samples')}
            </p>
          )}
          <ul className='space-y-4'>
            {(expanded ? rows : rows.slice(0, 5)).map((row) => (
              <li key={row.id} className='space-y-1.5'>
                <div className='flex flex-wrap items-baseline justify-between gap-x-3'>
                  <span className='min-w-0 text-sm font-semibold break-all'>
                    {row.name}
                  </span>
                  <span className='text-sm tabular-nums'>
                    {row.total
                      ? t('Failure rate {{rate}}', {
                          rate: formatPercent(row.rate * 100),
                        })
                      : t('No channel samples')}
                  </span>
                </div>
                <div
                  aria-hidden='true'
                  className='bg-muted flex h-2 overflow-hidden rounded-full'
                >
                  {row.total > 0 && (
                    <>
                      <span
                        className='bg-destructive'
                        style={{ width: `${row.rate * 100}%` }}
                      />
                      <span
                        className='bg-emerald-600 dark:bg-emerald-500'
                        style={{ width: `${(100 * row.success) / row.total}%` }}
                      />
                      <span
                        className='bg-slate-400'
                        style={{ width: `${(100 * row.other) / row.total}%` }}
                      />
                    </>
                  )}
                </div>
                {row.total > 0 && (
                  <p className='text-muted-foreground flex flex-wrap gap-x-3 text-xs tabular-nums'>
                    <span>
                      {t('Attempts')} {formatNumber(row.total, locale)}
                    </span>
                    <span className='text-destructive'>
                      {t('Failure')} {formatNumber(row.failed, locale)}
                    </span>
                    <span>
                      {row.deliveredQualityFailures > 0
                        ? t(
                            'Success {{total}} ({{affected}} failed quality checks)',
                            {
                              total: formatNumber(row.success, locale),
                              affected: formatNumber(
                                row.deliveredQualityFailures,
                                locale
                              ),
                            }
                          )
                        : `${t('Success')} ${formatNumber(row.success, locale)}`}
                    </span>
                    {row.other > 0 && (
                      <span>
                        {t('Other outcomes')} {formatNumber(row.other, locale)}
                      </span>
                    )}
                  </p>
                )}
                {row.failed > 0 && (
                  <div className='flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs'>
                    <span className='font-medium'>{t('Failure reasons')}</span>
                    {row.reasons.length ? (
                      row.reasons.map((item) => (
                        <span key={item.reason}>
                          {t(item.reason)} · {formatNumber(item.count, locale)}
                        </span>
                      ))
                    ) : (
                      <span>{t('failure_reason_unrecorded')}</span>
                    )}
                  </div>
                )}
              </li>
            ))}
          </ul>
          {rows.length > 5 && (
            <Button
              size='sm'
              variant='ghost'
              aria-expanded={expanded}
              onClick={() => setExpanded(!expanded)}
            >
              {expanded
                ? t('Collapse')
                : t('Show all channels ({{count}})', { count: rows.length })}
            </Button>
          )}
        </div>
      )}
    </section>
  )
}
