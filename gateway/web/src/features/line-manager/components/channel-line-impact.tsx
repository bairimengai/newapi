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

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'

import { getChannels, getConfig } from '../api'

export function ChannelLineImpact(props: {
  channelIds?: number[]
  disabledChannels?: boolean
}) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['line-manager', 'config'],
    queryFn: getConfig,
    staleTime: 10000,
    retry: false,
    meta: { errorToast: false },
  })
  const channels = useQuery({
    queryKey: ['line-manager', 'channels'],
    queryFn: getChannels,
    enabled: props.disabledChannels === true,
    retry: false,
    meta: { errorToast: false },
  })
  if (query.isPending || (props.disabledChannels && channels.isPending)) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('Checking affected routing lines...')}
      </p>
    )
  }
  if (query.isError || (props.disabledChannels && channels.isError)) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t(
          'Line impact could not be loaded. This does not block the native channel operation.'
        )}
      </p>
    )
  }
  const ids = new Set(
    props.disabledChannels
      ? (channels.data ?? [])
          .filter((channel) => channel.status !== 1)
          .map((channel) => channel.id)
      : props.channelIds
  )
  const impacts = query.data.config.routing.lines.flatMap((line) =>
    line.pools.flatMap((pool) =>
      pool.channels
        .filter((channel) => ids.has(channel.id))
        .map((channel) => ({
          key: `${line.id}/${pool.alias}/${channel.id}`,
          line: line.id,
          alias: pool.alias,
          channel: channel.id,
          alternatives: pool.channels
            .filter((candidate) => !ids.has(candidate.id) && candidate.enabled)
            .map((candidate) => `#${candidate.id}`)
            .join(', '),
        }))
    )
  )
  if (!impacts.length) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('No routing lines reference these channels.')}
      </p>
    )
  }
  return (
    <Alert>
      <AlertTitle>{t('Affected routing lines')}</AlertTitle>
      <AlertDescription>
        <ul className='space-y-1 text-xs'>
          {impacts.map((impact) => (
            <li key={impact.key}>
              {impact.line} / {impact.alias} / #{impact.channel} →{' '}
              {impact.alternatives || t('No remaining configured candidates')}
            </li>
          ))}
        </ul>
        <p className='mt-2'>
          {t(
            'If this channel becomes unavailable, routing automatically chooses remaining configured and eligible candidates. Deleted references stay visible until the configuration is updated; no replacement is invented.'
          )}
        </p>
      </AlertDescription>
    </Alert>
  )
}
