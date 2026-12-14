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
import { ArrowDown, ArrowUp, X } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { orderedModels, withModelOrder } from '../quick-config'
import type { Pool, NativeChannel } from '../types'
import { useMixTraffic } from '../use-mix-traffic'
import { ModelCapacity } from './model-capacity'
import { ModelDragHandle } from './model-drag-handle'

export function ModelPriorityList({
  pool,
  channels,
  onChange,
  onRemove,
  renderStatus,
  lineID,
}: {
  pool: Pool
  lineID?: string
  channels: NativeChannel[]
  onChange: (pool: Pool) => void
  renderStatus: (
    channel: Pool['channels'][number],
    model: Pool['channels'][number]['models'][number]
  ) => React.ReactNode
  onRemove: (channel: number, model: string) => void
}) {
  const { t } = useTranslation()
  const mixed = !!(pool.mix_groups?.length || pool.mix_singles?.length)
  const [showLimits, setShowLimits] = useState(false)
  const traffic = useMixTraffic(
    lineID ?? '',
    pool.alias,
    !!lineID && showLimits && !mixed
  )
  const [wholeChannel, setWholeChannel] = useState(false)
  const [over, setOver] = useState<number>()
  const rows = orderedModels(pool)
  function move(from: number, to: number) {
    if (to < 0 || to >= rows.length || from === to) return
    const moving = wholeChannel
      ? rows.filter((row) => row.channel.id === rows[from].channel.id)
      : [rows[from]]
    const selected = new Set(moving)
    if (selected.has(rows[to])) return
    const rest = rows.filter((row) => !selected.has(row))
    const down = to > from
    let at = rest.indexOf(rows[to])
    if (wholeChannel) {
      const targetChannel = rows[to].channel.id
      const channelIDs = rest.map((row) => row.channel.id)
      at = down
        ? channelIDs.lastIndexOf(targetChannel)
        : channelIDs.indexOf(targetChannel)
    }
    if (down) at++
    rest.splice(at, 0, ...moving)
    onChange(withModelOrder(pool, rest))
  }

  function neighbor(index: number, step: number) {
    let i = index + step
    while (wholeChannel && rows[i]?.channel.id === rows[index].channel.id) {
      i += step
    }
    return i
  }

  const content = (
    <div className='space-y-2 p-4'>
      {!mixed && (
        <div className='flex flex-wrap items-center gap-2'>
          <h4 className='me-auto text-sm font-semibold'>
            {t('Model call order')}
          </h4>
          {pool.mode !== 'model_priority' && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => onChange(withModelOrder(pool, rows))}
            >
              {t('Use this order')}
            </Button>
          )}
          {lineID && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              aria-pressed={showLimits}
              onClick={() => setShowLimits(!showLimits)}
            >
              {t('Concurrency limits')}
            </Button>
          )}
          <NativeSelect
            aria-label={t('Move together')}
            value={wholeChannel ? 'channel' : 'model'}
            onChange={(e) => setWholeChannel(e.target.value === 'channel')}
          >
            <NativeSelectOption value='model'>
              {t('Move one model')}
            </NativeSelectOption>
            <NativeSelectOption value='channel'>
              {t('Move entire channel')}
            </NativeSelectOption>
          </NativeSelect>
        </div>
      )}
      {!mixed && pool.mode !== 'model_priority' && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Channel scheduling is active. Reordering switches this alias to model call order.'
          )}
        </p>
      )}
      <ol
        data-rank-list
        className='max-h-[55dvh] divide-y overflow-y-auto rounded-md border empty:hidden'
      >
        {rows.map(({ channel, model }, index) => {
          const prev = neighbor(index, -1),
            next = neighbor(index, 1)
          const native = channels.find((c) => c.id === channel.id)
          const channelName = `#${channel.id} ${native?.name ?? t('Missing channel')}`
          const label = wholeChannel ? channelName : model.name
          return (
            <li
              key={JSON.stringify([channel.id, model.name])}
              data-model-rank={index}
              className={cn(
                'flex flex-wrap items-center gap-2 px-2 py-1',
                over === index && 'bg-accent ring-primary ring-inset ring-1'
              )}
            >
              {!mixed && (
                <>
                  <ModelDragHandle
                    label={label}
                    previous={prev}
                    next={next}
                    disabled={prev < 0 && next >= rows.length}
                    onHover={setOver}
                    onMove={(to) => move(index, to)}
                  />
                  <span className='text-muted-foreground text-sm tabular-nums'>
                    {formatNumber(index + 1)}
                  </span>
                </>
              )}
              <div className='min-w-0 grow basis-32 text-sm'>
                <div
                  title={model.name}
                  className={cn(
                    'line-clamp-2 break-all font-medium',
                    (!channel.enabled ||
                      !model.enabled ||
                      native?.status !== 1) &&
                      'text-muted-foreground'
                  )}
                >
                  {model.name}
                </div>
                <div className='text-muted-foreground text-xs break-all'>
                  {channelName}
                  {!channel.enabled && ` · ${t('Disabled in this pool')}`}
                  {native?.status !== 1 &&
                    ` · ${t('Native channel unavailable')}`}
                </div>
              </div>
              {renderStatus(channel, model)}
              {!mixed && showLimits && (
                <ModelCapacity
                  pool={pool}
                  target={{ channel_id: channel.id, model: model.name }}
                  data={traffic}
                  onChange={onChange}
                />
              )}
              <div className='ms-auto flex items-center gap-1'>
                <Switch
                  aria-label={`${t('Model enabled')} ${channelName} / ${model.name}`}
                  checked={model.enabled}
                  onCheckedChange={(enabled) =>
                    onChange({
                      ...pool,
                      channels: pool.channels.map((ch) =>
                        ch.id === channel.id
                          ? {
                              ...ch,
                              models: ch.models.map((m) =>
                                m.name === model.name ? { ...m, enabled } : m
                              ),
                            }
                          : ch
                      ),
                    })
                  }
                />
                {!mixed && (
                  <>
                    <Button
                      type='button'
                      size='icon-sm'
                      variant='ghost'
                      disabled={prev < 0}
                      aria-label={`${t(
                        wholeChannel ? 'Move channel up' : 'Move model up'
                      )} ${label}`}
                      onClick={() => move(index, prev)}
                    >
                      <ArrowUp />
                    </Button>
                    <Button
                      type='button'
                      size='icon-sm'
                      variant='ghost'
                      disabled={next >= rows.length}
                      aria-label={`${t(
                        wholeChannel ? 'Move channel down' : 'Move model down'
                      )} ${label}`}
                      onClick={() => move(index, next)}
                    >
                      <ArrowDown />
                    </Button>
                  </>
                )}
                <Button
                  type='button'
                  size='icon-sm'
                  variant='ghost'
                  aria-label={`${t('Remove model')} ${model.name}`}
                  title={t('Remove model')}
                  onClick={() => onRemove(channel.id, model.name)}
                >
                  <X />
                </Button>
              </div>
            </li>
          )
        })}
      </ol>
    </div>
  )
  return mixed ? (
    <details className='mx-4 my-2'>
      <summary className='cursor-pointer text-sm'>
        {t('Candidate management')}
      </summary>
      {content}
    </details>
  ) : (
    content
  )
}
