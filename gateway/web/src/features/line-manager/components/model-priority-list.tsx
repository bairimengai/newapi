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
import { ArrowDown, ArrowUp, GripVertical, X } from 'lucide-react'
import { useRef, useState, type PointerEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { orderedModels, withModelOrder } from '../quick-config'
import type { Pool, NativeChannel } from '../types'

export function ModelPriorityList({
  pool,
  channels,
  onChange,
  onRemove,
}: {
  pool: Pool
  channels: NativeChannel[]
  onChange: (pool: Pool) => void
  onRemove: (channel: number, model: string) => void
}) {
  const { t } = useTranslation()
  const list = useRef<HTMLOListElement>(null)
  const [wholeChannel, setWholeChannel] = useState(false)
  const [over, setOver] = useState<number>()
  const pointer = useRef<number | null>(null)
  const rows = orderedModels(pool)
  const hint = t(
    'Drag to change priority. Use arrow keys to move, Escape to cancel.'
  )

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

  function target(event: PointerEvent<HTMLButtonElement>) {
    const row = document
      .elementFromPoint(event.clientX, event.clientY)
      ?.closest<HTMLElement>('[data-model-rank]')
    return row && row.parentElement === list.current
      ? Number(row.dataset.modelRank)
      : -1
  }

  return (
    <div className='space-y-2 p-4'>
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
      {pool.mode !== 'model_priority' && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Channel scheduling is active. Reordering switches this alias to model call order.'
          )}
        </p>
      )}
      <ol ref={list} className='divide-y rounded-md border empty:hidden'>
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
              <Button
                type='button'
                variant='ghost'
                size='icon-sm'
                className='cursor-grab touch-none active:cursor-grabbing'
                aria-label={`${hint} ${label}`}
                title={hint}
                disabled={prev < 0 && next >= rows.length}
                onPointerDown={(e) => {
                  if (!e.isPrimary || e.button !== 0) return
                  pointer.current = e.pointerId
                  e.currentTarget.focus()
                  e.currentTarget.setPointerCapture(e.pointerId)
                }}
                onPointerMove={(e) => {
                  if (e.currentTarget.hasPointerCapture(e.pointerId)) {
                    setOver(target(e))
                  }
                }}
                onPointerUp={(e) => {
                  if (!e.currentTarget.hasPointerCapture(e.pointerId)) return
                  const to = target(e)
                  e.currentTarget.releasePointerCapture(e.pointerId)
                  setOver(undefined)
                  move(index, to)
                }}
                onLostPointerCapture={() => {
                  pointer.current = null
                  setOver(undefined)
                }}
                onKeyDown={(e) => {
                  if (
                    e.key === 'Escape' &&
                    pointer.current !== null &&
                    e.currentTarget.hasPointerCapture(pointer.current)
                  ) {
                    e.currentTarget.releasePointerCapture(pointer.current)
                    setOver(undefined)
                  }
                  if (
                    [
                      'ArrowLeft',
                      'ArrowUp',
                      'ArrowRight',
                      'ArrowDown',
                    ].includes(e.key)
                  ) {
                    e.preventDefault()
                    move(
                      index,
                      ['ArrowLeft', 'ArrowUp'].includes(e.key) ? prev : next
                    )
                  }
                }}
              >
                <GripVertical />
              </Button>
              <span className='text-muted-foreground text-sm tabular-nums'>
                {formatNumber(index + 1)}
              </span>
              <div className='min-w-28 flex-1 text-sm'>
                <div
                  className={cn(
                    'break-all font-medium',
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
}
