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
import { useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'

import { aliasExists } from '../quick-config'
import {
  newChannel,
  newLine,
  newPool,
  type Line,
  type NativeChannel,
  type RouteChannel,
} from '../types'

type Candidate = { channel: NativeChannel; model: string; key: string }

function buildLine(id: string, alias: string, selected: Candidate[]): Line {
  const line = { ...newLine(), id }
  if (!selected.length && !alias) return line
  const members = new Map<number, RouteChannel>()
  selected.forEach(({ channel, model }, index) => {
    const member = members.get(channel.id) ?? newChannel(channel.id)
    member.models.push({ name: model, enabled: true, position: index + 1 })
    members.set(channel.id, member)
  })
  line.pools = [
    { ...newPool(), alias: alias || id, channels: [...members.values()] },
  ]
  return line
}

export function QuickCreateLine({
  lines,
  channels,
  canSave,
  onClose,
  onCreate,
}: {
  lines: Line[]
  channels: NativeChannel[]
  canSave: boolean
  onClose: () => void
  onCreate: (line: Line, save: boolean) => void
}) {
  const { t } = useTranslation()
  const lineInput = useId()
  const aliasInput = useId()
  const [name, setName] = useState('')
  const [alias, setAlias] = useState('')
  const [filter, setFilter] = useState('')
  const [selected, setSelected] = useState<Candidate[]>([])
  const candidates = useMemo(
    () =>
      channels
        .filter((channel) => channel.status === 1)
        .flatMap((channel) =>
          [
            ...new Set(
              channel.models
                .split(',')
                .map((model) => model.trim())
                .filter(Boolean)
            ),
          ].map((model) => ({
            channel,
            model,
            key: JSON.stringify([channel.id, model]),
          }))
        ),
    [channels]
  )
  const query = filter.trim().toLowerCase()
  const matches = candidates.filter(({ channel, model }) =>
    [model, channel.name, `#${channel.id}`, channel.group].some((value) =>
      value.toLowerCase().includes(query)
    )
  )
  const id = name.trim()
  const effectiveAlias = alias.trim() || (selected.length ? id : '')
  const save = canSave && selected.length > 0
  const encoder = new TextEncoder()
  let lineError = ''
  if (lines.some((line) => line.id.trim() === id)) {
    lineError = t('Line IDs must be unique')
  } else if (encoder.encode(id).length > 120) {
    lineError = t('Line name exceeds 120 bytes')
  }
  let aliasError = ''
  if (effectiveAlias && aliasExists(effectiveAlias, lines, channels)) {
    aliasError = t('Model alias conflicts with an existing model or alias')
  } else if (
    effectiveAlias.includes(',') ||
    encoder.encode(effectiveAlias).length > 200
  ) {
    aliasError = t('Use at most 200 bytes and no commas for the alias')
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={t('New line')}
      description={t(
        'Select models in priority order. The alias defaults to the line name.'
      )}
      footer={
        <>
          <Button type='button' variant='outline' onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            disabled={!id || !!lineError || !!aliasError}
            onClick={() =>
              onCreate(buildLine(id, alias.trim(), selected), save)
            }
          >
            {save ? t('Create and save') : t('Add to draft')}
          </Button>
        </>
      }
      bodyClassName='space-y-4'
    >
      <div className='grid items-start gap-3 sm:grid-cols-2'>
        <Field>
          <FieldLabel htmlFor={lineInput}>{t('Line name')}</FieldLabel>
          <Input
            id={lineInput}
            value={name}
            aria-invalid={!!lineError}
            onChange={(e) => setName(e.target.value)}
          />
          {lineError && (
            <p role='alert' className='text-destructive text-sm'>
              {lineError}
            </p>
          )}
        </Field>
        <Field>
          <FieldLabel htmlFor={aliasInput}>
            {t('Public model alias (optional)')}
          </FieldLabel>
          <Input
            id={aliasInput}
            placeholder={id}
            value={alias}
            aria-invalid={!!aliasError}
            onChange={(e) => setAlias(e.target.value)}
          />
          {aliasError && (
            <p role='alert' className='text-destructive text-sm'>
              {aliasError}
            </p>
          )}
        </Field>
      </div>
      <div className='space-y-2'>
        <div className='flex items-center gap-2'>
          <Input
            type='search'
            aria-label={t('Search models or channels')}
            placeholder={t('Search models or channels')}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <span
            aria-live='polite'
            className='text-muted-foreground shrink-0 text-sm tabular-nums'
          >
            {selected.length} / {candidates.length}
          </span>
        </div>
        <div className='max-h-[38dvh] divide-y overflow-auto overscroll-contain rounded-lg border'>
          {!matches.length && (
            <p className='text-muted-foreground p-4 text-center text-sm'>
              {t('No matching models')}
            </p>
          )}
          {matches.map((candidate) => {
            const { key, model, channel } = candidate
            const index = selected.findIndex((item) => item.key === key)
            return (
              <label
                key={key}
                className='hover:bg-muted/50 has-[[aria-checked=true]]:bg-muted flex cursor-pointer items-center gap-3 px-3 py-2 text-sm'
              >
                <Checkbox
                  checked={index >= 0}
                  onCheckedChange={(checked) =>
                    setSelected((prev) =>
                      checked
                        ? [...prev, candidate]
                        : prev.filter((item) => item.key !== key)
                    )
                  }
                />
                <span className='min-w-0 break-all'>
                  <span className='block font-medium'>{model}</span>
                  <span className='text-muted-foreground text-xs'>
                    #{channel.id} {channel.name} · {channel.group}
                  </span>
                </span>
                {index >= 0 && (
                  <span
                    aria-hidden
                    className='text-primary ml-auto text-xs tabular-nums'
                  >
                    {index + 1}
                  </span>
                )}
              </label>
            )
          })}
        </div>
      </div>
    </Dialog>
  )
}
