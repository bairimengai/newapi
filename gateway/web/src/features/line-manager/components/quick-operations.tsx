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
import { useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import {
  applyLineStrategy,
  copyLine,
  patchCandidates,
  type CandidateSelection,
} from '../quick-config'
import { configSchema, type Config, type NativeChannel } from '../types'
import { PresetPanel } from './preset-panel'
import { RuntimeHealth } from './runtime-health'

export function QuickOperations(props: {
  channels: NativeChannel[]
  revision: number
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const lines = useWatch({ control: form.control, name: 'routing.lines' })
  const [scope, setScope] = useState('global')
  const [scopeID, setScopeID] = useState('')
  const [target, setTarget] = useState('')
  const [error, setError] = useState('')
  const [changed, setChanged] = useState(false)
  const [batchOpen, setBatchOpen] = useState(false)
  const apply = (operation: () => Config) => {
    try {
      form.reset(operation(), { keepDefaultValues: true })
      setError('')
      setChanged(true)
    } catch (cause) {
      setError(
        cause instanceof Error ? cause.message : t('Invalid configuration')
      )
    }
  }
  const bind = () =>
    apply(() => {
      const next = structuredClone(form.getValues())
      if (scope === 'global') next.routing.bindings.global = target
      else {
        const id = scopeID.trim()
        if (!id || (scope === 'tokens' && !/^[1-9]\d*$/.test(id))) {
          throw new Error('Enter a valid group or token identifier')
        }
        const map = {
          ...next.routing.bindings[scope as 'groups' | 'tokens'],
        }
        if (target) map[id] = target
        else delete map[id]
        next.routing.bindings[scope as 'groups' | 'tokens'] = map
      }
      return configSchema.parse(next)
    })
  return (
    <section className='space-y-4' aria-label={t('Quick operations')}>
      <div className='rounded-lg border p-4'>
        <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
          <h3 className='font-medium'>{t('Quick operations')}</h3>
          <div className='flex gap-2'>
            <PresetPanel
              revision={props.revision}
              channels={props.channels}
              onApply={(next) => apply(() => next)}
            />
            <Button
              type='button'
              variant='outline'
              onClick={() => setBatchOpen(true)}
            >
              {t('Batch edit candidates')}
            </Button>
          </div>
        </div>
        <p className='text-muted-foreground mb-4 text-sm'>
          {t(
            'Quick actions only change this draft. Review the impact and publish above to apply them to new requests.'
          )}
        </p>
        <div className='grid items-end gap-3 sm:grid-cols-4'>
          <Field>
            <FieldLabel htmlFor='quick-binding-scope'>
              {t('Quick binding scope')}
            </FieldLabel>
            <NativeSelect
              id='quick-binding-scope'
              value={scope}
              onChange={(event) => setScope(event.target.value)}
            >
              <NativeSelectOption value='global'>
                {t('Global default')}
              </NativeSelectOption>
              <NativeSelectOption value='groups'>
                {t('Group')}
              </NativeSelectOption>
              <NativeSelectOption value='tokens'>
                {t('Token ID')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
          <Field>
            <FieldLabel htmlFor='quick-binding-id'>
              {t('Scope identifier')}
            </FieldLabel>
            <Input
              id='quick-binding-id'
              value={scopeID}
              disabled={scope === 'global'}
              onChange={(event) => setScopeID(event.target.value)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='quick-binding-target'>
              {t('Switch to line')}
            </FieldLabel>
            <NativeSelect
              id='quick-binding-target'
              value={target}
              onChange={(event) => setTarget(event.target.value)}
            >
              <NativeSelectOption value=''>
                {scope === 'global'
                  ? t('Native routing')
                  : t('Remove override and inherit')}
              </NativeSelectOption>
              {lines.map((line) => (
                <NativeSelectOption key={line.id} value={line.id}>
                  {line.id}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Button type='button' onClick={bind}>
            {t('Apply binding to draft')}
          </Button>
        </div>
      </div>
      {error && (
        <p
          role='alert'
          className='text-destructive text-sm whitespace-pre-wrap'
        >
          {t(error)}
        </p>
      )}
      {changed && (
        <p role='status' className='text-muted-foreground text-sm'>
          {t('Draft updated. Preview and publish to activate.')}
        </p>
      )}
      <div className='grid gap-3 lg:grid-cols-2'>
        {lines.map((line) => (
          <article key={line.id} className='space-y-3 rounded-lg border p-4'>
            <RuntimeHealth line={line} config={form.getValues()} />
            <div className='flex flex-wrap items-center gap-2'>
              <h4 className='font-medium break-all'>{line.id}</h4>
              <Badge variant={line.enabled ? 'secondary' : 'destructive'}>
                {line.enabled ? t('Enabled') : t('Disabled')}
              </Badge>
            </div>
            <p className='text-muted-foreground text-sm break-all'>
              {line.pools
                .map(
                  (pool) =>
                    `${pool.alias} · ${pool.mode === 'weighted' ? t('Weighted allocation') : t('Sequential rotation')}`
                )
                .join(' / ')}
            </p>
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => apply(() => copyLine(form.getValues(), line.id))}
              >
                {t('Copy line')} {line.id}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() =>
                  apply(() =>
                    applyLineStrategy(form.getValues(), line.id, 'equal')
                  )
                }
              >
                {t('Equal weights')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() =>
                  apply(() =>
                    applyLineStrategy(form.getValues(), line.id, 'first')
                  )
                }
              >
                {t('First channel weight 4, others 1')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() =>
                  apply(() =>
                    applyLineStrategy(form.getValues(), line.id, 'primary')
                  )
                }
              >
                {t('First channel primary, others backup')}
              </Button>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Weight presets reset candidate priorities. Disabled candidates and model names are preserved.'
              )}
            </p>
          </article>
        ))}
      </div>
      <CandidateBatchDialog
        open={batchOpen}
        onOpenChange={setBatchOpen}
        channels={props.channels}
        onApply={(selected, patch) =>
          apply(() => patchCandidates(form.getValues(), selected, patch))
        }
      />
    </section>
  )
}

function CandidateBatchDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  channels: NativeChannel[]
  onApply: (
    selected: CandidateSelection[],
    patch: { weight?: number; priority?: number; enabled?: boolean }
  ) => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const lines = useWatch({ control: form.control, name: 'routing.lines' })
  const [selected, setSelected] = useState<string[]>([])
  const [weight, setWeight] = useState('')
  const [priority, setPriority] = useState('')
  const [enabled, setEnabled] = useState('unchanged')
  const candidates = lines.flatMap((line) =>
    line.pools.flatMap((pool) =>
      pool.channels.map((channel) => ({
        lineID: line.id,
        alias: pool.alias,
        channelID: channel.id,
      }))
    )
  )
  const candidateKey = (candidate: CandidateSelection) =>
    JSON.stringify([candidate.lineID, candidate.alias, candidate.channelID])
  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Batch edit candidates')}
      description={t(
        'Select candidates across lines and models. Blank values remain unchanged; an invalid batch changes nothing.'
      )}
      footer={
        <Button
          type='button'
          disabled={
            selected.length === 0 ||
            (!weight && !priority && enabled === 'unchanged')
          }
          onClick={() => {
            props.onApply(
              candidates.filter((candidate) =>
                selected.includes(candidateKey(candidate))
              ),
              {
                ...(weight !== '' ? { weight: Number(weight) } : {}),
                ...(priority !== '' ? { priority: Number(priority) } : {}),
                ...(enabled === 'unchanged'
                  ? {}
                  : { enabled: enabled === 'enabled' }),
              }
            )
            props.onOpenChange(false)
          }}
        >
          {t('Apply batch to draft')}
        </Button>
      }
    >
      <div className='space-y-4'>
        <div className='grid gap-3 sm:grid-cols-3'>
          <Field>
            <FieldLabel htmlFor='batch-weight'>{t('Batch weight')}</FieldLabel>
            <Input
              id='batch-weight'
              type='number'
              min={0}
              value={weight}
              onChange={(event) => setWeight(event.target.value)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='batch-priority'>
              {t('Batch priority')}
            </FieldLabel>
            <Input
              id='batch-priority'
              type='number'
              value={priority}
              onChange={(event) => setPriority(event.target.value)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='batch-enabled'>
              {t('Candidate availability')}
            </FieldLabel>
            <NativeSelect
              id='batch-enabled'
              value={enabled}
              onChange={(event) => setEnabled(event.target.value)}
            >
              <NativeSelectOption value='unchanged'>
                {t('Unchanged')}
              </NativeSelectOption>
              <NativeSelectOption value='enabled'>
                {t('Enabled')}
              </NativeSelectOption>
              <NativeSelectOption value='disabled'>
                {t('Disabled in selected pools')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
        </div>
        <div className='flex gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setSelected(candidates.map(candidateKey))}
          >
            {t('Select all')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setSelected([])}
          >
            {t('Clear selection')}
          </Button>
        </div>
        <div className='max-h-72 space-y-2 overflow-auto'>
          {candidates.map((candidate) => {
            const key = candidateKey(candidate)
            return (
              <label
                key={key}
                className='flex items-center gap-3 rounded-md border p-3 text-sm'
              >
                <Checkbox
                  checked={selected.includes(key)}
                  onCheckedChange={(checked) =>
                    setSelected((current) =>
                      checked
                        ? [...current, key]
                        : current.filter((item) => item !== key)
                    )
                  }
                />
                <span className='break-all'>
                  {candidate.lineID} / {candidate.alias} /{' '}
                  {props.channels.find(
                    (channel) => channel.id === candidate.channelID
                  )?.name ?? `#${candidate.channelID}`}
                </span>
              </label>
            )
          })}
        </div>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Disabling here only affects selected routing pools. Restore them explicitly or publish a previous configuration; native channel status is not changed.'
          )}
        </p>
      </div>
    </Dialog>
  )
}
