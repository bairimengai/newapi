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

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

import { getStates } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import type { Config, HealthState, Line } from '../types'

export function RuntimeHealth(props: {
  line: Line
  config: Config
  channelID?: number
  alias?: string
}) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    refetchInterval: 15000,
  })
  const channels = props.line.pools.flatMap((pool) => pool.channels)
  const states = (Array.isArray(query.data) ? query.data : []).filter(
    (state: HealthState) => {
      if (state.scope?.startsWith('route_')) {
        if (
          !props.config.policies?.enabled ||
          state.line_id !== props.line.id
        ) {
          return false
        }
        if (props.alias && state.alias && state.alias !== props.alias) {
          return false
        }
        return (
          !props.channelID ||
          !state.channel_id ||
          state.channel_id === props.channelID
        )
      }
      if (props.config.policies?.enabled && !props.config.policies.shared) {
        return false
      }
      return channels.some(
        (channel) =>
          channel.id === state.channel_id &&
          (!props.channelID || channel.id === props.channelID) &&
          (!state.model ||
            channel.models.some((model) => model.name === state.model))
      )
    }
  )
  return (
    <div className='space-y-1 text-xs'>
      <p className='font-medium'>{t('Runtime health')}</p>
      {query.isError ? (
        <p role='status'>
          {t('Health unavailable; do not assume this route is healthy.')}{' '}
          <Button
            type='button'
            size='sm'
            variant='link'
            onClick={() => {
              void query.refetch()
            }}
          >
            {t('Retry')}
          </Button>
        </p>
      ) : (
        <>
          {states.length === 0 && (
            <p className='text-muted-foreground'>
              {t('No runtime health observation yet')}
            </p>
          )}
          {states.map((state) => (
            <div key={state.key} className='flex flex-wrap items-center gap-1'>
              <span>
                {t(state.scope || 'model')}{' '}
                {state.channel_id ? `#${state.channel_id}` : ''} {state.alias}{' '}
                {state.model}
              </span>
              <Badge
                variant={
                  state.status === 'disabled' ? 'destructive' : 'outline'
                }
              >
                {t(state.status)}
              </Badge>
              {state.reason && (
                <span className='break-all'>
                  {diagnosticLabel(t, state.reason)}
                </span>
              )}
            </div>
          ))}
        </>
      )}
      <p className='text-muted-foreground'>
        {t(
          'Live observations apply to the published configuration; draft changes are not active yet.'
        )}
      </p>
    </div>
  )
}
