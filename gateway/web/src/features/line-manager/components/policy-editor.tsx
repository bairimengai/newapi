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
import { Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Controller, useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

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
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { Config } from '../types'
import {
  ConfigInput,
  ConfigSelect,
  ConfigToggle,
  StringListInput,
} from './config-fields'
import { NotificationSettings } from './notification-settings'

export function BindingEditor() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const lines = useWatch({ control: form.control, name: 'routing.lines' })
  const lineIDs = [...new Set(lines.map((line) => line.id).filter(Boolean))]
  const globalLine = useWatch({
    control: form.control,
    name: 'routing.bindings.global',
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Bindings and quick switching')}</CardTitle>
        <CardDescription>
          {t(
            'Token binding overrides group binding, then global default. Bindings never grant additional native model permissions. Leave global empty to keep unbound calls on native routing.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-5'>
        <ConfigSelect
          name='routing.bindings.global'
          label='Global default line'
          options={[
            { value: '', label: 'Native routing' },
            ...lineIDs.map((id) => ({
              value: id,
              label: id,
              translate: false,
            })),
            ...(globalLine && !lineIDs.includes(globalLine)
              ? [
                  {
                    value: globalLine,
                    label: `${globalLine} (${t('Missing line')})`,
                    translate: false,
                  },
                ]
              : []),
          ]}
        />
        <BindingMap scope='groups' />
        <BindingMap scope='tokens' />
      </CardContent>
    </Card>
  )
}

function BindingMap(props: { scope: 'groups' | 'tokens' }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const bindings =
    useWatch({
      control: form.control,
      name: `routing.bindings.${props.scope}`,
    }) ?? {}
  const lines = useWatch({ control: form.control, name: 'routing.lines' })
  const lineIDs = [...new Set(lines.map((line) => line.id).filter(Boolean))]
  const [target, setTarget] = useState('')
  const [line, setLine] = useState('')
  const validTarget =
    props.scope === 'tokens'
      ? /^[1-9]\d*$/.test(target.trim())
      : target.trim().length > 0
  const heading =
    props.scope === 'tokens' ? t('Token bindings') : t('Group bindings')
  const add = () => {
    if (!validTarget || !line || Object.hasOwn(bindings, target.trim())) {
      return
    }
    form.setValue(
      `routing.bindings.${props.scope}`,
      { ...bindings, [target.trim()]: line },
      { shouldDirty: true }
    )
    setTarget('')
  }
  return (
    <section className='space-y-3'>
      <h3 className='text-sm font-medium'>{heading}</h3>
      <p className='text-muted-foreground text-xs'>
        {props.scope === 'tokens'
          ? t(
              'Use the numeric token ID from API Keys, never paste an API key. Example: token 12 uses testing while other tokens use daily.'
            )
          : t(
              'Example: the vip group uses premium. A token-specific binding still takes precedence.'
            )}
      </p>
      {Object.entries(bindings).map(([key, value]) => (
        <div key={key} className='flex flex-wrap items-center gap-3'>
          <span className='min-w-24 font-mono text-sm break-all'>{key}</span>
          <NativeSelect
            aria-label={`${heading} ${key}`}
            value={value}
            onChange={(event) =>
              form.setValue(
                `routing.bindings.${props.scope}`,
                { ...bindings, [key]: event.target.value },
                { shouldDirty: true }
              )
            }
          >
            {!lines.some((item) => item.id === value) && (
              <NativeSelectOption value={value}>
                {value} ({t('Missing line')})
              </NativeSelectOption>
            )}
            {lineIDs.map((id) => (
              <NativeSelectOption key={id} value={id}>
                {id}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Button
            type='button'
            variant='ghost'
            aria-label={`${t('Remove binding')} ${key}`}
            onClick={() => {
              const next = { ...bindings }
              delete next[key]
              form.setValue(`routing.bindings.${props.scope}`, next, {
                shouldDirty: true,
              })
            }}
          >
            <Trash2 aria-hidden='true' />
          </Button>
        </div>
      ))}
      <FieldGroup className='grid gap-3 sm:grid-cols-[1fr_1fr_auto]'>
        <Field>
          <FieldLabel htmlFor={`${props.scope}-target`}>
            {props.scope === 'tokens' ? t('Token ID') : t('Group name')}
          </FieldLabel>
          <Input
            id={`${props.scope}-target`}
            inputMode={props.scope === 'tokens' ? 'numeric' : 'text'}
            value={target}
            onChange={(event) => setTarget(event.target.value)}
            placeholder={props.scope === 'tokens' ? '12' : 'vip'}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor={`${props.scope}-line`}>
            {t('Target line')}
          </FieldLabel>
          <NativeSelect
            id={`${props.scope}-line`}
            value={line}
            onChange={(event) => setLine(event.target.value)}
            className='w-full'
          >
            <NativeSelectOption value=''>
              {t('Select a line')}
            </NativeSelectOption>
            {lineIDs.map((id) => (
              <NativeSelectOption key={id} value={id}>
                {id}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Button
          type='button'
          variant='outline'
          className='self-end'
          disabled={
            !validTarget || !line || Object.hasOwn(bindings, target.trim())
          }
          onClick={add}
        >
          <Plus aria-hidden='true' />
          {t('Add binding')}
        </Button>
      </FieldGroup>
    </section>
  )
}

export function PolicyEditor() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const comparison = useWatch({
    control: form.control,
    name: 'health.comparison',
  })
  return (
    <div className='grid gap-4 xl:grid-cols-2'>
      <Card>
        <CardHeader>
          <CardTitle>{t('Output quality')}</CardTitle>
          <CardDescription>
            {t(
              'Quality rules classify the actual response. Token limits here judge health; they do not alter model prices or the request token limit.'
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup className='grid gap-4 sm:grid-cols-2'>
            <ConfigInput
              name='quality.max_first_text_ms'
              label='First text latency limit (ms)'
              help='0 disables the rule. A streaming text attempt fails if the first visible text arrives later than this limit.'
              numeric
              optional
              min={0}
            />
            <ConfigInput
              name='quality.min_output_tokens'
              label='Minimum output tokens'
              numeric
              min={0}
              help='Example: 5 treats a 2-token answer as a quality failure. Use 0 when short answers are valid.'
            />
            <ConfigInput
              name='quality.max_output_tokens'
              label='Maximum output tokens'
              numeric
              min={0}
              help='0 means no upper bound for quality evaluation.'
            />
            <ConfigSelect
              name='quality.unknown_usage'
              label='Unknown usage'
              options={[
                { value: 'observe', label: 'Observe without failing' },
                { value: 'fail', label: 'Treat unknown usage as failure' },
              ]}
            />
            <ConfigToggle
              name='quality.allow_estimated_tokens'
              label='Allow estimated tokens for health checks'
            />
            <ConfigToggle
              name='quality.empty_is_failure'
              label='Empty response counts as failure'
            />
            <ConfigToggle
              name='quality.require_text'
              label='Require text output'
              help='Enable only for text-only workloads. Valid tool calls or other non-text responses may otherwise be classified as failures.'
            />
          </FieldGroup>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>{t('Health decisions')}</CardTitle>
          <CardDescription>
            {t(
              'Automatic action starts after the minimum sample count. Select one comparison: success strictly below the threshold, or failure at or above the threshold. Only the selected threshold is used.'
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup className='grid gap-4 sm:grid-cols-2'>
            <ConfigInput
              name='health.window_seconds'
              label='Sample window (seconds)'
              numeric
              min={1}
              max={604800}
            />
            <ConfigInput
              name='health.min_samples'
              label='Minimum samples'
              numeric
              min={1}
              max={100000}
            />
            <ConfigInput
              name='health.max_samples'
              label='Maximum retained samples'
              numeric
              min={0}
              max={100000}
              help='Example: 100 keeps only the latest 100 independent samples within the time window. Must not be below the minimum; 0 uses the larger of 100 and the minimum.'
            />
            <ConfigSelect
              name='health.comparison'
              label='Threshold comparison'
              options={[
                {
                  value: 'success_below',
                  label: 'Success ratio below threshold',
                },
                {
                  value: 'failure_at_least',
                  label: 'Failure ratio at or above threshold',
                },
              ]}
            />
            {comparison === 'success_below' ? (
              <ConfigInput
                name='health.success_threshold'
                label='Minimum success ratio (0–1)'
                numeric
                min={0}
                max={1}
                step='0.01'
                help='Example: 0.8 triggers below 80%; exactly 80% does not trigger.'
              />
            ) : (
              <ConfigInput
                name='health.failure_threshold'
                label='Maximum failure ratio (0–1)'
                numeric
                min={0}
                max={1}
                step='0.01'
                help='Example: 0.2 triggers at 20% failures and above.'
              />
            )}
            <ConfigSelect
              name='health.action'
              label='Automatic action'
              options={[
                { value: 'disable', label: 'Temporarily disable' },
                { value: 'deprioritize', label: 'Move to lower priority' },
              ]}
            />
            <ConfigSelect
              name='health.scope'
              label='Decision scope'
              options={[
                { value: 'model', label: 'Channel and model pair' },
                { value: 'channel', label: 'Whole channel' },
                { value: 'both', label: 'Both scopes' },
              ]}
            />
            <ConfigToggle
              name='health.instant_failure'
              label='Allow immediate failure decisions'
              help='The first independent request ending in failure may trigger a penalty without waiting for minimum samples. A successful retry to the same target within that request still rescues the sample.'
            />
          </FieldGroup>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>{t('Scheduled recovery')}</CardTitle>
          <CardDescription>
            {t(
              'Probe automatically disabled candidates during the allowed time window. Example: 3 probes with 2 consecutive successes restores service. Probes may consume upstream tokens.'
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup className='grid gap-4 sm:grid-cols-2'>
            <ConfigToggle
              name='recovery.enabled'
              label='Enable scheduled recovery'
            />
            <ConfigSelect
              name='recovery.coverage_mode'
              label='Recovery coverage'
              options={[
                { value: '', label: 'Per alias (default)' },
                {
                  value: 'per_alias',
                  label: 'At least one normal candidate per alias',
                },
                { value: 'all', label: 'All configured candidates' },
              ]}
              help='Per-alias recovery requires a passing normal-priority candidate for each entry. Shared channel and model recovery still covers all configured targets.'
            />
            <ConfigInput
              name='recovery.cooldown_seconds'
              label='Recovery cooldown (seconds)'
              numeric
              optional
              min={0}
              max={604800}
              help='Leave empty to use 60 seconds. Zero explicitly disables the cooldown.'
            />
            <ConfigInput
              name='recovery.probe_interval_ms'
              label='Delay between recovery probes (ms)'
              numeric
              optional
              min={0}
              max={60000}
            />
            <ConfigToggle
              name='recovery.consecutive'
              label='Require consecutive successes'
            />
            <ConfigInput
              name='recovery.interval_seconds'
              label='Probe interval (seconds)'
              numeric
              min={10}
              max={604800}
            />
            <ConfigInput
              name='recovery.timeout_seconds'
              label='Probe timeout (seconds)'
              numeric
              min={1}
              max={300}
            />
            <ConfigInput
              name='recovery.attempts'
              label='Probes per recovery round'
              numeric
              min={1}
              max={100}
            />
            <ConfigInput
              name='recovery.successes'
              label='Successes required to recover'
              numeric
              min={1}
              max={100}
            />
            <ConfigInput
              name='recovery.timezone'
              label='Schedule timezone'
              placeholder='Asia/Shanghai'
            />
            <div className='grid grid-cols-2 gap-3'>
              <ConfigInput
                name='recovery.start_hour'
                label='Start hour'
                numeric
                min={0}
                max={23}
              />
              <ConfigInput
                name='recovery.end_hour'
                label='End hour'
                numeric
                min={0}
                max={24}
              />
            </div>
          </FieldGroup>
          <p className='text-muted-foreground mt-3 text-xs'>
            {t(
              'Example: 0 to 24 enables all-day recovery; 22 to 6 crosses midnight.'
            )}
          </p>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>{t('Email alerts')}</CardTitle>
          <CardDescription>
            {t(
              'Use the native SMTP settings. Alerts describe channel transitions, the reason, request reference and delivery retries. Delivery history is available in Events.'
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup>
            <ConfigToggle
              name='notifications.enabled'
              label='Enable email alerts'
            />
            <Controller
              control={form.control}
              name='notifications.recipients'
              render={({ field }) => (
                <Field>
                  <FieldLabel htmlFor='line-recipients'>
                    {t('Alert recipients')}
                  </FieldLabel>
                  <StringListInput
                    id='line-recipients'
                    value={field.value}
                    onChange={field.onChange}
                    multiline
                    placeholder='ops@example.com'
                  />
                  <FieldDescription>
                    {t(
                      'One address per line, up to 20 recipients. No API keys or response bodies are included.'
                    )}
                  </FieldDescription>
                </Field>
              )}
            />
            <ConfigInput
              name='notifications.max_retries'
              label='Maximum delivery attempts'
              numeric
              min={1}
              max={20}
            />
            <NotificationSettings />
          </FieldGroup>
        </CardContent>
      </Card>
    </div>
  )
}
