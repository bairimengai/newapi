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
import { Plus, Settings2, Trash2 } from 'lucide-react'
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

import { getStates } from '../api'
import { reconcileMixedPool } from '../mixed-pool'
import { healthFor } from '../operations-policy'
import { aliasExists, orderedModels, withModelOrder } from '../quick-config'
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
import { CandidateStatus, type CandidateStatusDraft } from './candidate-status'
import { AttemptBudget } from './line-editor'
import { MixedPoolEditor } from './mixed-pool-editor'
import { ModelPriorityList } from './model-priority-list'
import { QuickCreateLine } from './quick-create-line'

export function RoutingDesk({
  channels,
  published,
  initialLine,
  onLineChange,
  healthDraft,
  saveDraft,
  hasDraft,
  saving,
  onHealthEdit,
}: {
  channels: NativeChannel[]
  published: Config
  initialLine?: string
  onLineChange?: (id: string) => void
  hasDraft: boolean
  saveDraft?: () => void
  saving?: boolean
} & CandidateStatusDraft) {
  const health = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    refetchInterval: 15000,
  })
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const routing = useWatch({ control: form.control, name: 'routing' })
  const [selected, selectLocal] = useState(
    initialLine || routing.bindings.global || ''
  )
  function setSelected(id: string) {
    selectLocal(id)
    onLineChange?.(id)
  }
  const [creating, setCreating] = useState(false)
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  const index = Math.max(
    0,
    routing.lines.findIndex((item) => item.id === selected)
  )
  const line = routing.lines[index]
  const linePath = `routing.lines.${index}` as const
  const openAdd = (kind: boolean) => {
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
      pools: line.pools.map((pool, i) =>
        i === index ? reconcileMixedPool(value) : pool
      ),
    })
  }
  function removeCandidate(pi: number, id: number, name?: string) {
    const pool = line.pools[pi]
    const overrides = form.getValues('policies.overrides')
    const retained = overrides?.filter(
      (rule) =>
        !(
          rule.scope === 'candidate' &&
          rule.line_id === line.id &&
          rule.alias === pool.alias &&
          rule.channel_id === id &&
          (name === undefined || rule.model === name)
        )
    )
    if (retained && retained.length !== overrides?.length) {
      form.setValue('policies.overrides', retained, { shouldDirty: true })
    }
    updatePool(pi, {
      ...pool,
      channels:
        name === undefined
          ? pool.channels.filter((ch) => ch.id !== id)
          : pool.channels.map((ch) =>
              ch.id === id
                ? {
                    ...ch,
                    models: ch.models.filter((model) => model.name !== name),
                  }
                : ch
            ),
    })
  }
  function add() {
    const id = name.trim()
    if (!id) return
    if (aliasExists(id, routing.lines, channels)) {
      return setError(
        t('Model alias conflicts with an existing model or alias')
      )
    }
    const pool = { ...newPool(), alias: id }
    if (!line) {
      form.setValue(
        'routing.lines',
        [{ ...newLine(), id: 'default', pools: [pool] }],
        { shouldDirty: true }
      )
      setSelected('default')
    } else {
      updateLine({ ...line, pools: [...line.pools, pool] })
    }
    openAdd(false)
  }
  function renderStatus(
    alias: string,
    channel: RouteChannel,
    model: RouteChannel['models'][number]
  ) {
    return (
      <CandidateStatus
        published={published}
        lineID={line.id}
        alias={alias}
        channelID={channel.id}
        model={model.name}
        enabled={line.enabled && channel.enabled && model.enabled}
        native={channels.find((c) => c.id === channel.id)}
        states={
          !health.isError && Array.isArray(health.data)
            ? health.data
            : undefined
        }
        healthDraft={healthDraft}
        onHealthEdit={onHealthEdit}
      />
    )
  }
  return (
    <div className='grid min-w-0 gap-4 md:grid-cols-[11rem_minmax(0,1fr)] md:gap-5'>
      <aside className='min-w-0 space-y-2 border-b pb-3 md:border-r md:border-b-0 md:pr-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='text-sm font-semibold'>{t('Lines')}</h3>
          <Button
            type='button'
            size='sm'
            disabled={saving}
            onClick={() => setCreating(true)}
          >
            <Plus />
            {t('Quick create')}
          </Button>
        </div>
        <nav
          aria-label={t('Lines')}
          className='flex gap-1 overflow-auto p-1 md:max-h-[65vh] md:flex-col'
        >
          {routing.lines.map((item) => (
            <Button
              key={item.id}
              type='button'
              className='h-9 max-w-full shrink-0 justify-start gap-2 md:w-full'
              variant={item === line ? 'secondary' : 'ghost'}
              aria-pressed={item === line}
              title={item.id}
              onClick={() => {
                openAdd(false)
                setSelected(item.id)
              }}
            >
              <span
                aria-hidden
                className={
                  item.enabled
                    ? 'size-1.5 shrink-0 rounded-full bg-emerald-500'
                    : 'bg-muted-foreground size-1.5 shrink-0 rounded-full'
                }
              />
              <span className='truncate'>{item.id}</span>
              <span
                aria-hidden
                className='text-muted-foreground ml-auto text-xs tabular-nums'
              >
                {item.pools.length}
              </span>
            </Button>
          ))}
        </nav>
      </aside>
      {creating && (
        <QuickCreateLine
          lines={routing.lines}
          channels={channels}
          canSave={!hasDraft && !!saveDraft}
          onClose={() => setCreating(false)}
          onCreate={(next, save) => {
            form.setValue('routing.lines', [...routing.lines, next], {
              shouldDirty: true,
            })
            setSelected(next.id)
            setCreating(false)
            openAdd(!next.pools.length)
            if (save) saveDraft?.()
          }}
        />
      )}
      <section className='min-w-0 space-y-4'>
        <div className='flex flex-wrap items-center gap-2'>
          {line && <h3 className='mr-1 font-semibold break-all'>{line.id}</h3>}
          <Button type='button' variant='outline' onClick={() => openAdd(true)}>
            <Plus />
            {t('Add model alias')}
          </Button>
          {line && (!line.enabled || routing.lines.length > 1) && (
            <label className='flex items-center gap-2 text-sm'>
              <Switch
                checked={line.enabled}
                onCheckedChange={(enabled) => updateLine({ ...line, enabled })}
              />
              {t('Line enabled')}
            </label>
          )}
        </div>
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
        {adding && (
          <div className='flex flex-wrap items-center gap-2'>
            <Input
              autoFocus
              className='max-w-xs'
              aria-label={t('Public model alias')}
              placeholder={t('Public model alias')}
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
            <Button
              type='button'
              variant='ghost'
              onClick={() => openAdd(false)}
            >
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
              <Button
                type='button'
                size='icon-sm'
                variant='ghost'
                aria-label={t('Remove model alias')}
                onClick={() => {
                  updateLine({
                    ...line,
                    pools: line.pools.filter((_, i) => i !== pi),
                  })
                  const overrides = form.getValues('policies.overrides')
                  if (overrides) {
                    form.setValue(
                      'policies.overrides',
                      overrides.filter(
                        (rule) =>
                          rule.line_id !== line.id || rule.alias !== pool.alias
                      ),
                      { shouldDirty: true }
                    )
                  }
                }}
              >
                <Trash2 />
              </Button>
              <NativeSelect
                value=''
                aria-label={t('Add channel to pool')}
                onChange={(e) => {
                  const channel = newChannel(Number(e.target.value))
                  updatePool(pi, {
                    ...pool,
                    channels: [...pool.channels, channel],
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
            <MixedPoolEditor
              renderStatus={(ch, m) => renderStatus(pool.alias, ch, m)}
              onRemove={(id, name) => removeCandidate(pi, id, name)}
              saveDraft={saveDraft}
              saving={saving}
              pool={pool}
              lineID={line.id}
              channels={channels}
              onChange={(value) => updatePool(pi, value)}
              blocked={(target) => {
                const ch = pool.channels.find((c) => c.id === target.channel_id)
                const m = ch?.models.find((v) => v.name === target.model)
                return (
                  !ch?.enabled ||
                  !m?.enabled ||
                  channels.find((c) => c.id === target.channel_id)?.status !==
                    1 ||
                  healthFor(Array.isArray(health.data) ? health.data : [], {
                    scope: 'candidate',
                    line_id: line.id,
                    alias: pool.alias,
                    ...target,
                  }).block?.status === 'disabled'
                )
              }}
            />
            {!pool.mix_groups?.length && !pool.mix_singles?.length && (
              <ModelPriorityList
                lineID={line.id}
                pool={pool}
                channels={channels}
                onChange={(value) => updatePool(pi, value)}
                onRemove={(id, name) => removeCandidate(pi, id, name)}
                renderStatus={(ch, m) => renderStatus(pool.alias, ch, m)}
              />
            )}
            <div className='divide-y border-t'>
              <h4 className='bg-muted/40 px-4 py-2 text-sm font-medium'>
                {t('Channels')}
              </h4>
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
                  onRemove={() => removeCandidate(pi, member.id)}
                  onAddModels={(names) => {
                    const models = names.map((name) => ({
                      name,
                      enabled: true,
                    }))
                    const next = {
                      ...pool,
                      channels: pool.channels.map((ch) =>
                        ch.id === member.id
                          ? { ...ch, models: [...ch.models, ...models] }
                          : ch
                      ),
                    }
                    updatePool(
                      pi,
                      pool.mode === 'model_priority'
                        ? withModelOrder(next, [
                            ...orderedModels(pool),
                            ...models.map((model) => ({
                              channel: member,
                              model,
                            })),
                          ])
                        : next
                    )
                  }}
                  onChange={(value) =>
                    updatePool(
                      pi,
                      reconcileMixedPool(
                        {
                          ...pool,
                          channels: pool.channels.map((c, i) =>
                            i === ci ? value : c
                          ),
                        },
                        { from: member.id, to: value.id }
                      )
                    )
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
  onAddModels,
  onRemove,
  disableAcrossLine,
}: {
  member: RouteChannel
  pool: Pool
  channels: NativeChannel[]
  onChange: (value: RouteChannel) => void
  onAddModels: (names: string[]) => void
  onRemove: () => void
  disableAcrossLine?: () => void
}) {
  const { t } = useTranslation()
  const native = channels.find((c) => c.id === member.id)
  const [editing, setEditing] = useState(false)
  const [names, setNames] = useState('')
  const id = useId()
  const additions = [
    ...new Set(
      names
        .split(/[,，\r\n]+/)
        .map((m) => m.trim())
        .filter(Boolean)
    ),
  ].filter((n) => !member.models.some((m) => m.name === n))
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
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={`${t('Remove channel from pool')} #${member.id}`}
          title={t('Remove channel from pool')}
          onClick={onRemove}
        >
          <Trash2 />
        </Button>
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
      {(editing || !member.models.length) && (
        <div id={id} className='space-y-2 border-t pt-3'>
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
                  onClick={() => onAddModels([n])}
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
              onAddModels(additions)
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
