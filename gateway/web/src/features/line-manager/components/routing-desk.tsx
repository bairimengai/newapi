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
import { Copy, Plus, Settings2 } from 'lucide-react'
import { useId, useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import { copyLine } from '../quick-config'
import {
  newChannel,
  newLine,
  newPool,
  type Config,
  type Line,
  type NativeChannel,
  type Pool,
  type RouteChannel,
} from '../types'
import { CandidateModelChips } from './candidate-model-chips'
import { AttemptBudget } from './line-editor'

export function RoutingDesk({ channels }: { channels: NativeChannel[] }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const routing = useWatch({ control: form.control, name: 'routing' })
  const [selected, setSelected] = useState(routing.bindings.global ?? '')
  const [adding, setAdding] = useState<'line' | 'alias' | null>(null)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  const index = Math.max(
    0,
    routing.lines.findIndex((item) => item.id === selected)
  )
  const line = routing.lines[index]
  const linePath = `routing.lines.${index}` as const
  const openAdd = (kind: typeof adding) => {
    setAdding(kind)
    setName('')
    setError('')
  }
  function updateLine(value: Line) {
    form.setValue(linePath, value, { shouldDirty: true })
  }
  function updatePool(index: number, value: Pool) {
    updateLine({
      ...line,
      pools: line.pools.map((pool, i) => (i === index ? value : pool)),
    })
  }
  function add() {
    const id = name.trim()
    if (!id) return
    if (adding === 'line') {
      if (routing.lines.some((item) => item.id === id)) {
        return setError(t('Line IDs must be unique'))
      }
      form.setValue('routing.lines', [...routing.lines, { ...newLine(), id }], {
        shouldDirty: true,
      })
      setSelected(id)
    } else {
      if (line.pools.some((item) => item.alias === id)) {
        return setError(t('Model aliases must be unique within a line'))
      }
      updateLine({
        ...line,
        pools: [...line.pools, { ...newPool(), alias: id }],
      })
    }
    openAdd(null)
  }
  function duplicate() {
    try {
      const config = copyLine(form.getValues(), line.id)
      form.reset(config, { keepDefaultValues: true })
      setSelected(config.routing.lines.at(-1)?.id ?? line.id)
      openAdd(null)
    } catch (cause) {
      setError(
        cause instanceof Error ? cause.message : t('Invalid configuration')
      )
    }
  }
  return (
    <div className='grid min-w-0 gap-5 md:grid-cols-[minmax(10rem,15rem)_minmax(0,1fr)]'>
      <nav
        aria-label={t('Line Manager')}
        className='space-y-1 md:border-e md:pe-4'
      >
        <div className='flex items-center justify-between'>
          <span className='text-sm font-medium'>{t('Lines and models')}</span>
          <Button
            type='button'
            variant='ghost'
            aria-label={t('Add line')}
            title={t('Add line')}
            onClick={() => openAdd('line')}
          >
            <Plus />
          </Button>
        </div>
        {routing.lines.map((item) => (
          <Button
            type='button'
            key={item.id}
            variant={item.id === line?.id ? 'secondary' : 'ghost'}
            aria-pressed={item.id === line?.id}
            className='flex w-full justify-start'
            onClick={() => {
              setSelected(item.id)
              openAdd(null)
            }}
          >
            <span
              aria-label={t(item.enabled ? 'Enabled' : 'Disabled')}
              className={`size-2 shrink-0 rounded-full ${item.enabled ? 'bg-emerald-600' : 'bg-muted-foreground/40'}`}
            />
            <span className='truncate'>{item.id}</span>
            {item.id === routing.bindings.global && (
              <small className='text-muted-foreground ms-auto'>
                {t('Default')}
              </small>
            )}
          </Button>
        ))}
      </nav>
      <section className='min-w-0 space-y-4'>
        {line && (
          <div className='flex flex-wrap items-center gap-2 border-b pb-3'>
            <h2 className='me-1 text-lg font-semibold break-all'>{line.id}</h2>
            <Switch
              aria-label={t('Line enabled')}
              checked={line.enabled}
              onCheckedChange={(enabled) => updateLine({ ...line, enabled })}
            />
            <Button
              type='button'
              variant='ghost'
              aria-label={t('Copy line')}
              title={t('Copy line')}
              onClick={duplicate}
            >
              <Copy />
            </Button>
            <Button
              type='button'
              variant='outline'
              disabled={!line.enabled || routing.bindings.global === line.id}
              onClick={() =>
                form.setValue('routing.bindings.global', line.id, {
                  shouldDirty: true,
                })
              }
            >
              {t('Global default line')}
            </Button>
            <Button
              type='button'
              variant='outline'
              onClick={() => openAdd('alias')}
            >
              <Plus />
              {t('Add model alias')}
            </Button>
          </div>
        )}
        {line && (
          <Collapsible key={line.id}>
            <CollapsibleTrigger
              render={<Button type='button' variant='outline' />}
            >
              {t('Attempt budget')}
            </CollapsibleTrigger>
            <CollapsibleContent className='pt-2'>
              <AttemptBudget path={linePath} />
            </CollapsibleContent>
          </Collapsible>
        )}
        {!line && !adding && (
          <Button
            type='button'
            variant='outline'
            onClick={() => openAdd('line')}
          >
            <Plus />
            {t('Add line')}
          </Button>
        )}
        {adding && (
          <div className='flex flex-wrap items-center gap-2'>
            <Input
              autoFocus
              className='max-w-xs'
              aria-label={t(
                adding === 'line' ? 'Line ID' : 'Public model alias'
              )}
              placeholder={t(
                adding === 'line' ? 'Line ID' : 'Public model alias'
              )}
              value={name}
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                  e.preventDefault()
                  add()
                }
              }}
            />
            <Button type='button' disabled={!name.trim()} onClick={add}>
              {t('Add')}
            </Button>
            <Button type='button' variant='ghost' onClick={() => openAdd(null)}>
              {t('Cancel')}
            </Button>
          </div>
        )}
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        {line?.pools.map((pool, pi) => (
          <section
            key={JSON.stringify([line.id, pool.alias])}
            aria-label={pool.alias}
            className='overflow-hidden rounded-lg border'
          >
            <div className='bg-muted/40 flex flex-wrap items-center justify-between gap-2 px-4 py-2'>
              <h3 className='font-semibold break-all'>{pool.alias}</h3>
              <NativeSelect
                value=''
                aria-label={t('Add channel to pool')}
                onChange={(e) => {
                  const channel = newChannel(Number(e.target.value))
                  updatePool(pi, {
                    ...pool,
                    channels: [...pool.channels, { ...channel, models: [] }],
                  })
                }}
              >
                <NativeSelectOption value='' disabled>
                  {t('Add channel to pool')}
                </NativeSelectOption>
                {channels
                  .filter(
                    (c) =>
                      c.status === 1 &&
                      !pool.channels.some((member) => member.id === c.id)
                  )
                  .map((c) => (
                    <NativeSelectOption key={c.id} value={c.id}>
                      #{c.id} {c.name}
                    </NativeSelectOption>
                  ))}
              </NativeSelect>
            </div>
            <div className='divide-y'>
              {pool.channels.map((member, ci) => (
                <ChannelRow
                  key={member.id}
                  member={member}
                  pool={pool}
                  channels={channels}
                  disableAcrossLine={
                    line.pools.filter((p) =>
                      p.channels.some((c) => c.id === member.id && c.enabled)
                    ).length > 1
                      ? () =>
                          updateLine({
                            ...line,
                            pools: line.pools.map((p) => ({
                              ...p,
                              channels: p.channels.map((c) =>
                                c.id === member.id
                                  ? { ...c, enabled: false }
                                  : c
                              ),
                            })),
                          })
                      : undefined
                  }
                  onRemoveModel={(name) => {
                    const overrides = form.getValues('policies.overrides')
                    const retained = overrides?.filter(
                      (rule) =>
                        !(
                          rule.scope === 'candidate' &&
                          rule.line_id === line.id &&
                          rule.alias === pool.alias &&
                          rule.channel_id === member.id &&
                          rule.model === name
                        )
                    )
                    if (retained && retained.length !== overrides?.length) {
                      form.setValue('policies.overrides', retained, {
                        shouldDirty: true,
                      })
                    }
                    updatePool(pi, {
                      ...pool,
                      channels: pool.channels.map((c, i) =>
                        i === ci
                          ? {
                              ...c,
                              models: c.models.filter((m) => m.name !== name),
                            }
                          : c
                      ),
                    })
                  }}
                  onPrefer={() => {
                    const top = Math.max(
                      ...pool.channels
                        .filter((c) => c.id !== member.id)
                        .map((c) => c.priority)
                    )
                    updatePool(pi, {
                      ...pool,
                      channels: pool.channels.map((c, i) =>
                        i === ci
                          ? {
                              ...c,
                              enabled: true,
                              priority: Math.max(c.priority, top + 1),
                              weight: c.weight || 1,
                            }
                          : c
                      ),
                    })
                  }}
                  onChange={(value) =>
                    updatePool(pi, {
                      ...pool,
                      channels: pool.channels.map((c, i) =>
                        i === ci ? value : c
                      ),
                    })
                  }
                />
              ))}
            </div>
          </section>
        ))}
      </section>
    </div>
  )
}

function ChannelRow({
  member,
  pool,
  channels,
  onChange,
  onPrefer,
  onRemoveModel,
  disableAcrossLine,
}: {
  member: RouteChannel
  pool: Pool
  channels: NativeChannel[]
  onChange: (value: RouteChannel) => void
  onRemoveModel: (name: string) => void
  onPrefer: () => void
  disableAcrossLine?: () => void
}) {
  const { t } = useTranslation()
  const native = channels.find((c) => c.id === member.id)
  const [editing, setEditing] = useState(false)
  const [names, setNames] = useState('')
  const id = useId()
  const preferred =
    member.enabled &&
    (pool.mode !== 'weighted' || member.weight > 0) &&
    pool.channels.every(
      (c) => c.id === member.id || c.priority < member.priority
    )
  const additions = [
    ...new Set(
      names
        .split(/[,，\r\n]+/)
        .map((m) => m.trim())
        .filter(Boolean)
    ),
  ].filter((n) => !member.models.some((m) => m.name === n))
  function append(items: string[]) {
    onChange({
      ...member,
      models: [
        ...member.models,
        ...items.map((name) => ({ name, enabled: true })),
      ],
    })
  }
  return (
    <div className='space-y-2 px-4 py-3'>
      <div className='flex flex-wrap items-center gap-3'>
        <Switch
          checked={member.enabled}
          aria-label={`${t('Candidate enabled')} #${member.id}`}
          onCheckedChange={(enabled) => onChange({ ...member, enabled })}
        />
        <NativeSelect
          className='max-w-full'
          aria-label={`${t('Replace channel')} #${member.id}`}
          value={member.id}
          onChange={(e) => onChange({ ...member, id: Number(e.target.value) })}
        >
          <NativeSelectOption value={member.id}>
            #{member.id} {native?.name ?? t('Missing channel')}
          </NativeSelectOption>
          {channels
            .filter(
              (c) =>
                c.status === 1 &&
                !pool.channels.some((slot) => slot.id === c.id)
            )
            .map((c) => (
              <NativeSelectOption key={c.id} value={c.id}>
                #{c.id} {c.name}
              </NativeSelectOption>
            ))}
        </NativeSelect>
        {native?.status !== 1 && (
          <small className='text-destructive'>
            {t('Native channel unavailable')}
          </small>
        )}
        {disableAcrossLine && (
          <Button type='button' variant='ghost' onClick={disableAcrossLine}>
            {t('Disable this channel in all pools of this line')}
          </Button>
        )}
        {pool.channels.length > 1 && (
          <Button
            type='button'
            variant='outline'
            disabled={
              native?.status !== 1 ||
              !member.models.some((m) => m.enabled) ||
              preferred
            }
            onClick={onPrefer}
          >
            {preferred ? t('Preferred channel') : t('Prefer this channel')}
          </Button>
        )}
        <Button
          type='button'
          className='ms-auto'
          variant='ghost'
          aria-expanded={editing || !member.models.length}
          aria-controls={id}
          onClick={() => setEditing(!editing)}
        >
          <Settings2 />
          {t('Models')}
        </Button>
      </div>
      <CandidateModelChips
        member={member}
        onChange={onChange}
        onRemove={onRemoveModel}
      />
      {(editing || !member.models.length) && (
        <div id={id} className='space-y-2 border-t pt-3'>
          <NativeSelect
            aria-label={t('Model scheduling')}
            value={member.model_mode}
            onChange={(event) =>
              onChange({
                ...member,
                model_mode:
                  event.target.value === 'priority' ? 'priority' : 'rotate',
              })
            }
          >
            <NativeSelectOption value='priority'>
              {t('Always start with first model')}
            </NativeSelectOption>
            <NativeSelectOption value='rotate'>
              {t('Rotate model starting point')}
            </NativeSelectOption>
          </NativeSelect>
          <div className='flex flex-wrap gap-2'>
            {[
              ...new Set(
                (native?.models ?? '')
                  .split(',')
                  .map((s) => s.trim())
                  .filter(Boolean)
              ),
            ]
              .filter((n) => !member.models.some((m) => m.name === n))
              .map((n) => (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  key={n}
                  className='max-w-full break-all whitespace-normal'
                  onClick={() => append([n])}
                >
                  <Plus />
                  {n}
                </Button>
              ))}
          </div>
          <Textarea
            aria-label={t('Add models, one per line or separated by commas')}
            placeholder={t('Add models, one per line or separated by commas')}
            value={names}
            onChange={(e) => setNames(e.target.value)}
          />
          <Button
            type='button'
            variant='outline'
            disabled={!additions.length}
            onClick={() => {
              append(additions)
              setNames('')
              setEditing(false)
            }}
          >
            {t('Add model')}
          </Button>
        </div>
      )}
    </div>
  )
}
