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
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
import {
  Controller,
  useFieldArray,
  useFormContext,
  useWatch,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'

import {
  newChannel,
  newLine,
  newPool,
  type Config,
  type NativeChannel,
} from '../types'
import {
  ConfigInput,
  ConfigSelect,
  ConfigToggle,
  StringListInput,
} from './config-fields'

export function LineEditor(props: { channels: NativeChannel[] }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const lines = useFieldArray({ control: form.control, name: 'routing.lines' })
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <p className='text-muted-foreground max-w-3xl text-sm'>
          {t(
            'One line contains multiple model aliases. Each alias chooses channels, then an explicitly configured upstream model. Prices and native model permissions stay unchanged.'
          )}
        </p>
        <Button
          type='button'
          variant='outline'
          onClick={() => lines.append(newLine())}
        >
          <Plus aria-hidden='true' />
          {t('Add line')}
        </Button>
      </div>
      {lines.fields.length === 0 && (
        <EmptyState
          title={t('No routing lines yet')}
          description={t(
            'Add a line, create model alias a, then add channels and their upstream models. Unbound calls keep native routing.'
          )}
        />
      )}
      {lines.fields.map((field, index) => (
        <LineCard
          key={field.id}
          index={index}
          channels={props.channels}
          onRemove={() => lines.remove(index)}
        />
      ))}
    </div>
  )
}

function LineCard(props: {
  index: number
  channels: NativeChannel[]
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const path = `routing.lines.${props.index}` as const
  const value = useWatch({ control: form.control, name: path })
  const pools = useFieldArray({ control: form.control, name: `${path}.pools` })
  return (
    <Card>
      <CardHeader className='flex-row flex-wrap items-start justify-between gap-3'>
        <div className='space-y-1'>
          <CardTitle>{value.id || t('New line')}</CardTitle>
          <CardDescription>
            {t(
              'Changes apply to new requests after publication. In-flight requests keep their starting configuration.'
            )}
          </CardDescription>
        </div>
        <Button type='button' variant='ghost' onClick={props.onRemove}>
          <Trash2 aria-hidden='true' />
          {t('Remove line')}
        </Button>
      </CardHeader>
      <CardContent className='space-y-5'>
        <FieldGroup className='grid gap-4 sm:grid-cols-3'>
          <ConfigInput
            name={`${path}.id`}
            label='Line ID'
            placeholder='daily'
            help='Example: daily or testing. Bindings and fallback lines reference this ID.'
          />
          <ConfigInput
            name={`${path}.version`}
            label='Line version'
            numeric
            min={1}
          />
          <ConfigToggle name={`${path}.enabled`} label='Line enabled' />
        </FieldGroup>
        <Controller
          control={form.control}
          name={`${path}.fallbacks`}
          render={({ field }) => (
            <Field>
              <FieldLabel htmlFor={`${path}-fallbacks`}>
                {t('Fallback lines in order')}
              </FieldLabel>
              <StringListInput
                id={`${path}-fallbacks`}
                value={field.value ?? []}
                onChange={field.onChange}
                placeholder='backup, emergency'
              />
              <FieldDescription>
                {t(
                  'Example: backup, emergency. Only these configured lines may be used after this line fails; all attempts share the total budget.'
                )}
              </FieldDescription>
            </Field>
          )}
        />
        <AttemptBudget path={path} />
        <div className='flex items-center justify-between gap-2'>
          <h3 className='font-medium'>{t('Model alias pools')}</h3>
          <Button
            type='button'
            variant='outline'
            onClick={() => pools.append(newPool())}
          >
            <Plus aria-hidden='true' />
            {t('Add model alias')}
          </Button>
        </div>
        {pools.fields.map((field, index) => (
          <PoolEditor
            key={field.id}
            lineIndex={props.index}
            poolIndex={index}
            channels={props.channels}
            onRemove={() => pools.remove(index)}
          />
        ))}
      </CardContent>
    </Card>
  )
}

function PoolEditor(props: {
  lineIndex: number
  poolIndex: number
  channels: NativeChannel[]
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const path =
    `routing.lines.${props.lineIndex}.pools.${props.poolIndex}` as const
  const ranked =
    useWatch({ control: form.control, name: `${path}.mode` }) ===
    'model_priority'
  const channels = useFieldArray({
    control: form.control,
    name: `${path}.channels`,
  })
  return (
    <section className='bg-muted/20 space-y-4 rounded-lg border p-4'>
      <FieldGroup className='grid items-start gap-4 sm:grid-cols-[1fr_1fr_auto]'>
        <ConfigInput
          name={`${path}.alias`}
          label='Public model alias'
          placeholder='a'
          help='Clients send model: a. Upstream model names below are explicit substitutions, never inferred.'
        />
        <ConfigSelect
          name={`${path}.mode`}
          label='Channel scheduling'
          options={[
            { value: 'model_priority', label: 'Model call order' },
            { value: 'sequential', label: 'Sequential round-robin' },
            { value: 'weighted', label: 'Weighted distribution' },
          ]}
          help={
            ranked
              ? 'Model call order'
              : 'Priority chooses the preferred tier. Weight divides new requests within that tier; round-robin follows channel order.'
          }
        />
        <Button type='button' variant='ghost' onClick={props.onRemove}>
          <Trash2 aria-hidden='true' />
          {t('Remove alias')}
        </Button>
      </FieldGroup>
      {channels.fields.map((field, index) => (
        <ChannelEditor
          key={field.id}
          path={`${path}.channels.${index}`}
          channels={props.channels}
          index={index}
          ranked={ranked}
          count={channels.fields.length}
          move={(to) => channels.move(index, to)}
          onRemove={() => channels.remove(index)}
        />
      ))}
      <Button
        type='button'
        variant='outline'
        onClick={() => channels.append(newChannel())}
      >
        <Plus aria-hidden='true' />
        {t('Add channel to pool')}
      </Button>
    </section>
  )
}

function ChannelEditor(props: {
  path: `routing.lines.${number}.pools.${number}.channels.${number}`
  channels: NativeChannel[]
  index: number
  ranked: boolean
  count: number
  move: (to: number) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const value = useWatch({ control: form.control, name: props.path })
  const models = useFieldArray({
    control: form.control,
    name: `${props.path}.models`,
  })
  const native = props.channels.find((channel) => channel.id === value.id)
  const options = [
    { value: '0', label: 'Select a native channel' },
    ...props.channels.map((channel) => ({
      value: String(channel.id),
      label: `#${channel.id} ${channel.name}`,
    })),
  ]
  if (value.id && !native) {
    options.push({
      value: String(value.id),
      label: `#${value.id} (${t('Missing channel')})`,
    })
  }
  return (
    <div className='bg-background space-y-4 rounded-lg border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex items-center gap-2'>
          <span className='text-sm font-medium'>
            {t('Channel')} {props.index + 1}
          </span>
          {native && (
            <Badge variant={native.status === 1 ? 'outline' : 'destructive'}>
              {native.status === 1
                ? t('Enabled')
                : t('Native channel unavailable')}
            </Badge>
          )}
        </div>
        <div className='flex flex-wrap gap-1'>
          <Button
            type='button'
            variant='ghost'
            disabled={props.index === 0}
            aria-label={t('Move channel up')}
            onClick={() => props.move(props.index - 1)}
          >
            <ArrowUp aria-hidden='true' />
          </Button>
          <Button
            type='button'
            variant='ghost'
            disabled={props.index === props.count - 1}
            aria-label={t('Move channel down')}
            onClick={() => props.move(props.index + 1)}
          >
            <ArrowDown aria-hidden='true' />
          </Button>
          <Button type='button' variant='ghost' onClick={props.onRemove}>
            <Trash2 aria-hidden='true' />
            {t('Remove')}
          </Button>
        </div>
      </div>
      <FieldGroup className='grid gap-4 sm:grid-cols-2 xl:grid-cols-5'>
        <ConfigSelect
          name={`${props.path}.id`}
          label='Native channel'
          options={options}
          numeric
        />
        {!props.ranked && (
          <>
            <ConfigInput
              name={`${props.path}.priority`}
              label='Priority'
              numeric
              help='Higher numbers are tried first.'
            />
            <ConfigInput
              name={`${props.path}.weight`}
              label='Weight'
              numeric
              min={0}
              help='Example: 3 and 1 distribute about 75% and 25% of new assignments.'
            />
            <ConfigSelect
              name={`${props.path}.model_mode`}
              label='Model scheduling'
              options={[
                { value: 'rotate', label: 'Rotate model starting point' },
                { value: 'priority', label: 'Always start with first model' },
              ]}
            />
          </>
        )}
        <ConfigToggle
          name={`${props.path}.enabled`}
          label='Candidate enabled'
        />
      </FieldGroup>
      {native && (
        <p className='text-muted-foreground text-xs break-all'>
          {t('Native models')}: {native.models || t('None')}
        </p>
      )}
      {!props.ranked && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Model order is explicit. Move a model up or down to change its order; retries stay within the configured budgets.'
          )}
        </p>
      )}
      {models.fields.map((field, index) => (
        <div
          key={field.id}
          className='grid items-start gap-3 sm:grid-cols-[1fr_auto_auto]'
        >
          <ConfigInput
            name={`${props.path}.models.${index}.name`}
            label='Upstream model name'
            placeholder='gpt-4.1'
          />
          {props.ranked && (
            <ConfigInput
              name={`${props.path}.models.${index}.position`}
              label='Position in model list'
              numeric
              optional
              min={0}
            />
          )}
          <ConfigToggle
            name={`${props.path}.models.${index}.enabled`}
            label='Model enabled'
          />
          <div className='flex gap-1 pt-5'>
            <Button
              type='button'
              variant='ghost'
              disabled={props.ranked || index === 0}
              aria-label={t('Move model up')}
              onClick={() => models.move(index, index - 1)}
            >
              <ArrowUp aria-hidden='true' />
            </Button>
            <Button
              type='button'
              variant='ghost'
              disabled={props.ranked || index === models.fields.length - 1}
              aria-label={t('Move model down')}
              onClick={() => models.move(index, index + 1)}
            >
              <ArrowDown aria-hidden='true' />
            </Button>
            <Button
              type='button'
              variant='ghost'
              aria-label={t('Remove model')}
              onClick={() => models.remove(index)}
            >
              <Trash2 aria-hidden='true' />
            </Button>
          </div>
        </div>
      ))}
      <Button
        type='button'
        variant='outline'
        onClick={() => models.append({ name: '', enabled: true })}
      >
        <Plus aria-hidden='true' />
        {t('Add upstream model')}
      </Button>
    </div>
  )
}

export function AttemptBudget({ path }: { path: `routing.lines.${number}` }) {
  const { t } = useTranslation()
  return (
    <FieldSet className='rounded-lg border p-4'>
      <FieldLegend className='px-1' variant='label'>
        {t('Attempt budget')}
      </FieldLegend>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Counts include the initial request. Example: 2 attempts per model, 3 per channel, 4 per line and 6 in total; limits are never reset by switching.'
        )}
      </p>
      <FieldGroup className='grid gap-3 sm:grid-cols-3 xl:grid-cols-5'>
        <ConfigInput
          name={`${path}.budget.candidate`}
          label='Per model attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.channel`}
          label='Per channel attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.line`}
          label='Per line attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.total`}
          label='Total attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.timeout_ms`}
          label='Total timeout (ms)'
          numeric
          min={0}
        />
      </FieldGroup>
      <ConfigToggle
        name={`${path}.skip_failed_models`}
        label='Skip failed models across channels for this request'
        help='After a retryable error, skip this upstream model name on all channels and fallback lines for the rest of the request.'
      />
    </FieldSet>
  )
}
