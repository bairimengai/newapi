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
import { ArrowDown, ArrowUp } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import type { Config, NativeChannel } from '../types'

export function ModelDirectory({ channels }: { channels: NativeChannel[] }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const orders = useWatch({ control: form.control, name: 'model_order' })
  const [search, setSearch] = useState('')
  const entries = useMemo(() => {
    const byModel = new Map<string, NativeChannel[]>()
    for (const channel of channels) {
      for (const name of new Set(
        channel.models
          .split(',')
          .map((m) => m.trim())
          .filter(Boolean)
      )) {
        const rows = byModel.get(name) ?? []
        rows.push(channel)
        byModel.set(name, rows)
      }
    }
    for (const [name, rows] of byModel) {
      const order = orders && Object.hasOwn(orders, name) ? orders[name] : []
      const rank = new Map(order.map((id, i) => [id, i]))
      rows.sort(
        (a, b) =>
          (rank.get(a.id) ?? order.length) - (rank.get(b.id) ?? order.length) ||
          (b.priority ?? 0) - (a.priority ?? 0) ||
          a.id - b.id
      )
    }
    return [...byModel].sort(([a], [b]) => a.localeCompare(b))
  }, [channels, orders])
  function move(
    name: string,
    rows: NativeChannel[],
    index: number,
    offset: number
  ) {
    const ids = rows.map((row) => row.id)
    const [id] = ids.splice(index, 1)
    ids.splice(index + offset, 0, id)
    form.setValue(
      'model_order',
      { ...orders, [name]: ids },
      { shouldDirty: true }
    )
  }
  const needle = search.trim().toLowerCase()
  const matches = entries.filter(
    ([name, rows]) =>
      name.toLowerCase().includes(needle) ||
      rows.some((row) => row.name.toLowerCase().includes(needle))
  )
  return (
    <section className='space-y-3' aria-label={t('Real models')}>
      <Input
        className='max-w-md'
        placeholder={t('Search models...')}
        aria-label={t('Search models...')}
        value={search}
        onChange={(event) => setSearch(event.target.value)}
      />
      {!matches.length && (
        <p className='text-muted-foreground py-5 text-center text-sm'>
          {t('No model found.')}
        </p>
      )}
      <div className='divide-y rounded-lg border empty:hidden'>
        {matches.map(([name, rows]) => (
          <section key={name} aria-label={name} className='divide-y'>
            {rows.map((row, i) => (
              <div
                key={row.id}
                className='flex flex-wrap items-center gap-2 px-3 py-2 text-sm'
              >
                <span className='text-muted-foreground w-6 tabular-nums'>
                  {i + 1}
                </span>
                <div className='min-w-0 flex-1 basis-44 break-all'>
                  <strong>{name}</strong>{' '}
                  <span className='text-muted-foreground'>
                    · #{row.id} {row.name}
                  </span>
                </div>
                <span className='text-muted-foreground max-w-48 text-xs break-all'>
                  {row.group}
                </span>
                <Badge variant={row.status === 1 ? 'secondary' : 'outline'}>
                  {t(row.status === 1 ? 'Enabled' : 'Disabled')}
                </Badge>
                <div className='flex'>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    disabled={i === 0}
                    aria-label={[t('Move up'), name, row.name].join(' ')}
                    onClick={() => move(name, rows, i, -1)}
                  >
                    <ArrowUp />
                  </Button>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    disabled={i === rows.length - 1}
                    aria-label={[t('Move down'), name, row.name].join(' ')}
                    onClick={() => move(name, rows, i, 1)}
                  >
                    <ArrowDown />
                  </Button>
                </div>
              </div>
            ))}
          </section>
        ))}
      </div>
    </section>
  )
}
