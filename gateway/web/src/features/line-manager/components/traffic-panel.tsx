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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, Settings2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getTraffic, redistributeQueue, type Traffic } from '../api'
import type { NativeChannel } from '../types'

export function TrafficPanel({
  channels,
  onSettings,
}: {
  channels: NativeChannel[]
  onSettings: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const [selected, setSelected] = useState<number | null>(null)
  const traffic = useQuery({
    queryKey: ['line-manager', 'traffic'],
    queryFn: ({ queryKey }) =>
      getTraffic(client.getQueryData<Traffic>(queryKey)?.retry_capability_at),
    refetchInterval: 10000,
    retry: false,
    meta: { errorToast: false },
  })
  const reroute = useMutation({
    mutationFn: redistributeQueue,
    retry: false,
    meta: { errorToast: false },
    onSettled: () => {
      setSelected(null)
      void client.invalidateQueries({ queryKey: ['line-manager', 'traffic'] })
    },
  })
  const data = traffic.data
  const names = new Map(channels.map((channel) => [channel.id, channel.name]))
  const rows = (data?.channels ?? [])
    .slice()
    .sort(
      (a, b) =>
        b.queued - a.queued ||
        b.inflight - a.inflight ||
        a.channel_id - b.channel_id
    )
  const showNumber = (value: number | null) =>
    value == null ? t('Unknown') : formatNumber(value, locale)
  return (
    <section
      aria-labelledby='queue-traffic-title'
      className='bg-card min-w-0 rounded-xl border'
    >
      <header className='flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3'>
        <h2
          id='queue-traffic-title'
          className='flex items-center gap-2 font-semibold'
        >
          <Activity className='text-muted-foreground size-4' aria-hidden />
          {t('Gateway traffic')}
        </h2>
        <Button size='sm' variant='outline' onClick={onSettings}>
          <Settings2 aria-hidden />
          {t('Queue settings')}
        </Button>
      </header>
      {traffic.isPending && <LoadingState />}
      {traffic.isError && (
        <ErrorState
          description={getServerErrorMessage(traffic.error)}
          onRetry={() => void traffic.refetch()}
        />
      )}
      {traffic.isSuccess && data && (
        <div className='space-y-4 p-4'>
          <dl className='bg-muted/40 grid grid-cols-3 gap-x-2 rounded-lg p-3'>
            {(
              [
                [
                  t('Requests in the last 60 seconds'),
                  data.requests_last_minute,
                ],
                [t('In-flight calls'), data.inflight],
                [t('Queued at gateway'), data.queued],
              ] as const
            ).map(([label, value]) => (
              <div key={label} className='min-w-0'>
                <dt className='text-muted-foreground text-xs'>{label}</dt>
                <dd className='mt-1 text-xl font-semibold tabular-nums'>
                  {showNumber(value)}
                </dd>
              </div>
            ))}
          </dl>
          <p className='text-muted-foreground text-xs'>
            {t('Enhanced routing only. Each incoming request counts once.')} ·{' '}
            {t('Updated')}{' '}
            {new Date(traffic.dataUpdatedAt).toLocaleTimeString(locale)}
          </p>
          {data.channels === null ? (
            <p className='text-sm'>
              {t(
                'This gateway version reports totals only. Per-channel queues and redistribution require a gateway update.'
              )}
            </p>
          ) : (
            <>
              {!data.redistribution_supported && (
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Queue redistribution is available on single-instance gateways.'
                  )}
                </p>
              )}
              {rows.length === 0 && (
                <p className='text-muted-foreground text-sm'>
                  {t('All channel queues are idle.')}
                </p>
              )}
              <ul className='divide-y'>
                {rows.map((row) => (
                  <li
                    key={row.channel_id}
                    className='flex flex-wrap items-center justify-between gap-2 py-2'
                  >
                    <div className='min-w-0'>
                      <strong className='text-sm break-all'>
                        {names.get(row.channel_id) || `#${row.channel_id}`}
                      </strong>
                      <div className='text-muted-foreground text-xs tabular-nums'>
                        {t('In-flight calls')} {showNumber(row.inflight)} ·{' '}
                        {t('Queued at gateway')} {showNumber(row.queued)}
                      </div>
                    </div>
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={
                        !data.redistribution_supported ||
                        row.queued === 0 ||
                        reroute.isPending
                      }
                      onClick={() => {
                        reroute.reset()
                        setSelected(row.channel_id)
                      }}
                    >
                      {t('Redistribute queue')}
                    </Button>
                  </li>
                ))}
              </ul>
            </>
          )}
        </div>
      )}
      {reroute.isSuccess && (
        <p role='status' className='px-4 pb-3 text-sm'>
          {t(
            'Queue signals sent: {{n}}. Check the rotation log for outcomes.',
            { n: reroute.data.signaled }
          )}
        </p>
      )}
      {reroute.isError && (
        <p role='alert' className='text-destructive px-4 pb-3 text-sm'>
          {getServerErrorMessage(reroute.error)}
        </p>
      )}
      <ConfirmDialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open && !reroute.isPending) setSelected(null)
        }}
        title={t('Redistribute queue for {{channel}}?', {
          channel: names.get(selected ?? 0) || `#${selected}`,
        })}
        desc={t(
          'Waiting text requests will try another configured channel. Requests without an eligible alternative may fail. In-flight calls continue.'
        )}
        confirmText={t('Redistribute queue')}
        isLoading={reroute.isPending}
        disabled={
          !traffic.isSuccess ||
          !data?.redistribution_supported ||
          !rows.some((row) => row.channel_id === selected && row.queued > 0)
        }
        handleConfirm={() => {
          if (selected !== null) reroute.mutate(selected)
        }}
      />
    </section>
  )
}
