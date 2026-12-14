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

import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { reconcileMixedPool } from '../mixed-pool'
import type { Config, NativeChannel } from '../types'

export function ReplaceCandidate(props: { channels: NativeChannel[] }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const lines = useWatch({ control: form.control, name: 'routing.lines' })
  const [source, setSource] = useState('')
  const [target, setTarget] = useState('')
  const [changed, setChanged] = useState(false)
  const slots = lines.flatMap((line, li) =>
    line.pools.flatMap((pool, pi) =>
      pool.channels.map((channel, ci) => ({
        key: JSON.stringify([line.id, pool.alias, channel.id]),
        li,
        pi,
        ci,
        pool,
        channel,
        label: [
          line.id,
          pool.alias,
          `#${channel.id}`,
          props.channels.find((c) => c.id === channel.id)?.name,
        ]
          .filter(Boolean)
          .join(' / '),
      }))
    )
  )
  const selected = slots.find((slot) => slot.key === source)
  const options = props.channels.filter(
    (c) =>
      c.status === 1 &&
      !selected?.pool.channels.some((slot) => slot.id === c.id)
  )
  const destination = options.find((c) => String(c.id) === target)
  if (!slots.length) {
    return (
      <div className='space-y-3 rounded-lg border p-4'>
        <p>{t('Add a channel to a model pool before replacing it.')}</p>
        <Button variant='outline' render={<Link to='/line-manager' />}>
          {t('Line Manager')}
        </Button>
      </div>
    )
  }
  return (
    <section
      aria-label={t('Replace channel')}
      className='space-y-3 rounded-lg border p-4'
    >
      <h3 className='font-medium'>{t('Replace channel')}</h3>
      <div className='grid items-end gap-3 sm:grid-cols-[1fr_1fr_auto]'>
        <Field>
          <FieldLabel htmlFor='monitor-source'>
            {t('Line / alias / channel')}
          </FieldLabel>
          <NativeSelect
            id='monitor-source'
            value={source}
            onChange={(e) => {
              setSource(e.target.value)
              setTarget('')
              setChanged(false)
            }}
          >
            <NativeSelectOption value=''>
              {t('Select a native channel')}
            </NativeSelectOption>
            {slots.map((s) => (
              <NativeSelectOption key={s.key} value={s.key}>
                {s.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Field>
          <FieldLabel htmlFor='monitor-destination'>
            {t('Replacement channel')}
          </FieldLabel>
          <NativeSelect
            id='monitor-destination'
            value={target}
            disabled={!selected}
            onChange={(e) => setTarget(e.target.value)}
          >
            <NativeSelectOption value=''>
              {t('Select a native channel')}
            </NativeSelectOption>
            {options.map((c) => (
              <NativeSelectOption key={c.id} value={String(c.id)}>
                #{c.id} {c.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Button
          type='button'
          variant='outline'
          disabled={!selected || !destination}
          onClick={() => {
            if (!selected || !destination) return
            form.setValue(
              `routing.lines.${selected.li}.pools.${selected.pi}`,
              reconcileMixedPool(
                {
                  ...selected.pool,
                  channels: selected.pool.channels.map((c, i) =>
                    i === selected.ci ? { ...c, id: destination.id } : c
                  ),
                },
                { from: selected.channel.id, to: destination.id }
              ),
              { shouldDirty: true, shouldValidate: true }
            )
            setChanged(true)
            setSource('')
            setTarget('')
          }}
        >
          {t('Apply to draft')}
        </Button>
      </div>
      {selected && (
        <p className='text-muted-foreground text-sm'>
          {t('Target model')}:{' '}
          {selected.channel.models.map((m) => m.name).join(', ')}
        </p>
      )}
      {changed && (
        <p role='status'>
          {t('Draft updated. Preview and publish to activate.')}
        </p>
      )}
    </section>
  )
}
