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
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatNumber } from '@/lib/format'

import { orderedModels, poolModeLabels } from '../quick-config'
import type { Config, NativeChannel } from '../types'
import { RuntimeHealth } from './runtime-health'

export function ModelDirectory(props: { channels: NativeChannel[] }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const routing = useWatch({ control: form.control, name: 'routing' })
  const [search, setSearch] = useState('')
  const needle = search.trim().toLowerCase()
  const entries = routing.lines.flatMap((line) =>
    line.pools
      .filter((pool) => !needle || pool.alias.toLowerCase().includes(needle))
      .map((pool) => ({ line, pool }))
  )
  return (
    <section className='space-y-4' aria-label={t('Draft model directory')}>
      <div className='flex flex-wrap items-center gap-2'>
        <Input
          aria-label={t('Search entry model')}
          placeholder={t('Search entry model')}
          value={search}
          onChange={(event) => setSearch(event.target.value)}
          className='max-w-md'
        />
        <Button type='button' variant='outline' render={<Link to='/pricing' />}>
          {t('Native model pricing')}
        </Button>
        <Button type='button' variant='outline' render={<Link to='/users' />}>
          {t('Native user permissions')}
        </Button>
        <Button
          type='button'
          variant='outline'
          render={<Link to='/channels' />}
        >
          {t('Native channels')}
        </Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'The directory reflects the local draft. Actual calls also require native model and group permissions; pricing stays unchanged.'
        )}
      </p>
      {entries.length === 0 && (
        <EmptyState title={t('No matching entry models')} />
      )}
      <div className='grid gap-4 lg:grid-cols-2'>
        {entries.map(({ line, pool }) => (
          <article
            key={`${line.id}:${pool.alias}`}
            className='min-w-0 space-y-3 rounded-lg border p-4'
          >
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='font-medium break-all'>{pool.alias}</h3>
              <Badge variant='outline'>{line.id}</Badge>
              <Badge variant={line.enabled ? 'secondary' : 'destructive'}>
                {line.enabled ? t('Enabled') : t('Disabled')}
              </Badge>
              <Badge variant='outline'>{t(poolModeLabels[pool.mode])}</Badge>
            </div>
            <p className='text-muted-foreground text-sm'>
              {t('Bound scopes')}:{' '}
              {routing.bindings.global === line.id ? t('Global default') : ''}{' '}
              {Object.entries(routing.bindings.groups ?? {})
                .filter(([, id]) => id === line.id)
                .map(([group]) => `${t('Group')}: ${group}`)
                .join(' · ')}{' '}
              {Object.entries(routing.bindings.tokens ?? {})
                .filter(([, id]) => id === line.id)
                .map(([token]) => `${t('Token ID')}: ${token}`)
                .join(' · ') || ''}
            </p>
            {pool.mode === 'model_priority' && (
              <ol className='list-inside list-decimal text-sm'>
                {orderedModels(pool).map(({ channel, model }) => (
                  <li
                    className='break-all'
                    key={JSON.stringify([channel.id, model.name])}
                  >
                    {model.name} · #{channel.id}{' '}
                    {(!channel.enabled || !model.enabled) && t('Disabled')}
                  </li>
                ))}
              </ol>
            )}
            <ol className='space-y-2'>
              {pool.channels.map((channel) => {
                const native = props.channels.find(
                  (item) => item.id === channel.id
                )
                let status = t('Enabled')
                if (!native) status = t('Missing channel')
                else if (native.status !== 1) {
                  status = t('Native channel disabled')
                } else if (!channel.enabled) status = t('Disabled in this pool')
                return (
                  <li
                    key={channel.id}
                    className='bg-muted/40 rounded-md p-3 text-sm'
                  >
                    <div className='flex flex-wrap justify-between gap-2'>
                      <span>
                        {native?.name ?? `#${channel.id}`} · {status}
                      </span>
                      {pool.mode !== 'model_priority' && (
                        <span>
                          {t('Priority')}: {formatNumber(channel.priority)} ·{' '}
                          {t('Weight')}: {formatNumber(channel.weight)}
                        </span>
                      )}
                    </div>
                    <p className='mt-1 font-mono text-xs break-all'>
                      {channel.models
                        .map(
                          (model) =>
                            `${model.name}${model.enabled ? '' : ` (${t('Disabled')})`}`
                        )
                        .join(' → ')}
                    </p>
                    <RuntimeHealth
                      line={line}
                      config={form.getValues()}
                      channelID={channel.id}
                      alias={pool.alias}
                    />
                    {pool.mode !== 'model_priority' && (
                      <p className='text-muted-foreground mt-1 text-xs'>
                        {channel.model_mode === 'rotate'
                          ? t('Rotate upstream models')
                          : t('Prioritize upstream model order')}
                      </p>
                    )}
                  </li>
                )
              })}
            </ol>
          </article>
        ))}
      </div>
    </section>
  )
}
