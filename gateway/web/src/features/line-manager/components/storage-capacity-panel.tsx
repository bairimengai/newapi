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

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { readManager } from '../api'

export type StorageCapacity = {
  observed_at: number
  database_engine: string
  database_bytes: number | null
  database_size_available: boolean
  diagnostic_estimated_bytes: number
  trace_records: number
  attempt_records: number
  sample_records: number
  history_hours: number
  net_growth_bytes_per_day: number | null
  projected_diagnostic_bytes_30_days: number | null
}

export function StorageCapacityPanel() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const query = useQuery({
    queryKey: ['line-manager', 'capacity'],
    queryFn: () => readManager<StorageCapacity>('/capacity'),
    staleTime: 60_000,
  })
  const megabytes = (value: number | null) =>
    value == null
      ? t('Unknown')
      : `${formatNumber(value / 1048576, locale)} MiB`
  const refresh = () => {
    void query.refetch()
  }
  return (
    <section
      className='space-y-3 rounded-lg border p-4'
      aria-labelledby='storage-capacity-heading'
    >
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 id='storage-capacity-heading' className='font-medium'>
          {t('Storage capacity and growth')}
        </h3>
        <Button variant='outline' onClick={refresh} disabled={query.isFetching}>
          {t('Refresh capacity')}
        </Button>
      </div>
      {query.isPending && <LoadingState />}
      {query.isError && <ErrorState onRetry={refresh} />}
      {query.data && (
        <>
          <dl className='grid gap-4 text-sm sm:grid-cols-2 lg:grid-cols-3'>
            <div>
              <dt className='text-muted-foreground'>
                {t('Primary database allocated size')}
              </dt>
              <dd>{megabytes(query.data.database_bytes)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>
                {t('Estimated diagnostic data size')}
              </dt>
              <dd>{megabytes(query.data.diagnostic_estimated_bytes)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>
                {t('Estimated net daily growth')}
              </dt>
              <dd>{megabytes(query.data.net_growth_bytes_per_day)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>
                {t('Estimated diagnostic size in 30 days')}
              </dt>
              <dd>
                {megabytes(query.data.projected_diagnostic_bytes_30_days)}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Request records')}</dt>
              <dd>{formatNumber(query.data.trace_records, locale)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Attempt records')}</dt>
              <dd>{formatNumber(query.data.attempt_records, locale)}</dd>
            </div>
          </dl>
          {query.data.net_growth_bytes_per_day == null && (
            <p role='status' className='text-sm'>
              {t(
                'Growth is unknown until observations span at least one hour.'
              )}
            </p>
          )}
          {!query.data.database_size_available && (
            <p className='text-sm'>
              {t(
                'Database allocation statistics are unavailable; diagnostic estimates remain separate.'
              )}
            </p>
          )}
          <p className='text-muted-foreground text-sm'>
            {t(
              'Diagnostic estimates sample recent requests and attempts, exclude indexes and other tables, and may differ from disk usage. Growth includes cleanup and is not a storage guarantee.'
            )}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t('Sample records')}:{' '}
            {formatNumber(query.data.sample_records, locale)} ·{' '}
            {t('Observation window hours')}:{' '}
            {formatNumber(query.data.history_hours, locale)} ·{' '}
            {formatTimestamp(query.data.observed_at)}
          </p>
        </>
      )}
    </section>
  )
}
