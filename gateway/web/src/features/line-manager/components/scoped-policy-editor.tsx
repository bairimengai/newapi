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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useFormContext, useWatch, type FieldPath } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { Config } from '../types'
import { ConfigInput, ConfigSelect, ConfigToggle } from './config-fields'

const labels: Record<string, string> = {
  max_first_text_ms: 'First text latency limit (ms)',
  min_output_tokens: 'Minimum output tokens',
  max_output_tokens: 'Maximum output tokens',
  allow_estimated_tokens: 'Allow estimated tokens for health checks',
  unknown_usage: 'Unknown usage',
  require_text: 'Require text output',
  empty_is_failure: 'Empty response counts as failure',
  window_seconds: 'Sample window (seconds)',
  min_samples: 'Minimum samples',
  max_samples: 'Maximum retained samples',
  comparison: 'Threshold comparison',
  success_threshold: 'Minimum success ratio (0–1)',
  failure_threshold: 'Maximum failure ratio (0–1)',
  instant_failure: 'Allow immediate failure decisions',
  action: 'Automatic action',
  scope: 'Decision scope',
  enabled: 'Enable scheduled recovery',
  interval_seconds: 'Probe interval (seconds)',
  attempts: 'Probes per recovery round',
  timezone: 'Schedule timezone',
  start_hour: 'Start hour',
  end_hour: 'End hour',
  timeout_seconds: 'Probe timeout (seconds)',
  cooldown_seconds: 'Recovery cooldown (seconds)',
  probe_interval_ms: 'Delay between recovery probes (ms)',
}
const options: Record<string, string[]> = {
  unknown_usage: ['observe', 'fail'],
  comparison: ['success_below', 'failure_at_least'],
  action: ['disable', 'deprioritize'],
  scope: ['model', 'channel', 'both'],
}
const sections = ['quality', 'health', 'recovery'] as const
type Section = (typeof sections)[number]

function SectionFields({
  prefix,
  value,
}: {
  prefix: string
  value: Config[Section]
}) {
  return (
    <div className='grid gap-3 sm:grid-cols-2'>
      {Object.entries(
        prefix.endsWith('.recovery')
          ? {
              cooldown_seconds: undefined,
              probe_interval_ms: undefined,
              ...value,
            }
          : value
      ).map(([key, v]) => {
        if (['coverage_mode', 'successes', 'consecutive'].includes(key)) {
          return null
        }
        if (key === 'scope' && prefix.startsWith('policies.overrides.')) {
          return null
        }
        const name = `${prefix}.${key}` as FieldPath<Config>
        const label = labels[key] ?? key
        if (typeof v === 'boolean') {
          return <ConfigToggle key={key} name={name} label={label} />
        }
        if (options[key]) {
          return (
            <ConfigSelect
              key={key}
              name={name}
              label={label}
              options={options[key].map((value) => ({
                value,
                label: value,
              }))}
            />
          )
        }
        return (
          <ConfigInput
            key={key}
            name={name}
            label={label}
            numeric={
              typeof v === 'number' ||
              key === 'cooldown_seconds' ||
              key === 'probe_interval_ms'
            }
            optional={key === 'cooldown_seconds' || key === 'probe_interval_ms'}
            step={key.includes('threshold') ? '0.01' : undefined}
          />
        )
      })}
    </div>
  )
}

export function ScopedPolicyEditor({ quick = false }: { quick?: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const cfg = useWatch({ control: form.control }) as Config
  const [scope, setScope] = useState<'line' | 'alias' | 'candidate'>(
    quick ? 'line' : 'candidate'
  )
  const [initialSection, setInitialSection] = useState<Section>(
    quick ? 'quality' : 'health'
  )
  const [selectedTarget, setSelectedTarget] = useState('')
  type Target = {
    line_id: string
    alias?: string
    channel_id?: number
    model?: string
  }
  const targets = cfg.routing.lines.flatMap<Target>((line) => {
    if (scope === 'line') return [{ line_id: line.id }]
    return line.pools.flatMap<Target>((pool) => {
      const alias = { line_id: line.id, alias: pool.alias }
      if (scope === 'alias') return [alias]
      return pool.channels.flatMap((channel) =>
        channel.models.map((model) => ({
          ...alias,
          channel_id: channel.id,
          model: model.name,
        }))
      )
    })
  })
  const target =
    targets.find((entry) => JSON.stringify(entry) === selectedTarget) ??
    targets[0]
  const overrides = cfg.policies?.overrides ?? []
  const shared = cfg.policies?.shared
  const preview = useMutation({
    mutationFn: async () => {
      const config = structuredClone(form.getValues())
      const response = await api.post<{
        success: boolean
        message?: string
        data: { new_window_keys: string[]; penalties_preserved: boolean }
      }>('/api/line-manager/policies/preview', { config })
      return {
        ...requireServerSuccess(response.data).data,
        snapshot: JSON.stringify(config),
      }
    },
  })
  const add = () => {
    if (!target) return
    if (
      overrides.some(
        (rule) =>
          rule.scope === scope &&
          rule.line_id === target.line_id &&
          (scope === 'line' || rule.alias === target.alias) &&
          (scope !== 'candidate' ||
            (rule.channel_id === target.channel_id &&
              rule.model === target.model))
      )
    ) {
      return
    }
    const linePolicy =
      scope !== 'line' &&
      overrides.find(
        (rule) => rule.scope === 'line' && rule.line_id === target.line_id
      )
    const aliasPolicy =
      scope === 'candidate' &&
      overrides.find(
        (rule) =>
          rule.scope === 'alias' &&
          rule.line_id === target.line_id &&
          rule.alias === target.alias
      )
    const inherited =
      (aliasPolicy && aliasPolicy[initialSection]) ||
      (linePolicy && linePolicy[initialSection]) ||
      cfg[initialSection]
    form.setValue(
      'policies',
      {
        ...cfg.policies,
        enabled: cfg.policies?.enabled ?? true,
        overrides: [
          ...overrides,
          {
            scope,
            line_id: target.line_id,
            ...(scope !== 'line' ? { alias: target.alias } : {}),
            ...(scope === 'candidate'
              ? { channel_id: target.channel_id, model: target.model }
              : {}),
            [initialSection]: structuredClone(
              quick ? inherited : cfg[initialSection]
            ),
          },
        ],
      },
      { shouldDirty: true }
    )
  }
  return (
    <section
      className='space-y-4 rounded-lg border p-4'
      aria-label={t('Scoped health policies')}
    >
      <h3 className='font-medium'>{t('Scoped health policies')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Candidate overrides alias, alias overrides line, and line overrides global defaults. Shared channel health uses a separate explicit policy.'
        )}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Scoped policies automatically penalize individual candidates by default. Whole-line or alias penalties require an explicit health override at that scope; quality-only and recovery-only overrides do not enable them.'
        )}
      </p>
      {cfg.policies ? (
        <ConfigToggle name='policies.enabled' label='Enable scoped policies' />
      ) : (
        <Button
          type='button'
          variant='outline'
          onClick={() =>
            form.setValue(
              'policies',
              { enabled: false, overrides: [] },
              { shouldDirty: true }
            )
          }
        >
          {t('Initialize scoped policies')}
        </Button>
      )}
      <div className='flex flex-wrap items-end gap-3'>
        <Field className='min-w-40 flex-1'>
          <FieldLabel htmlFor='override-scope'>
            {t('Override scope')}
          </FieldLabel>
          <NativeSelect
            id='override-scope'
            value={scope}
            onChange={(e) => setScope(e.target.value as typeof scope)}
          >
            {['line', 'alias', 'candidate'].map((v) => (
              <NativeSelectOption key={v} value={v}>
                {t(v)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Field className='min-w-56 flex-[2]'>
          <FieldLabel htmlFor='override-target'>
            {t('Configured target')}
          </FieldLabel>
          <NativeSelect
            id='override-target'
            value={target ? JSON.stringify(target) : ''}
            onChange={(e) => setSelectedTarget(e.target.value)}
          >
            {targets.map((v) => (
              <NativeSelectOption
                key={JSON.stringify(v)}
                value={JSON.stringify(v)}
              >
                {[
                  v.line_id,
                  v.alias,
                  v.channel_id && `#${v.channel_id}`,
                  v.model,
                ]
                  .filter(Boolean)
                  .join(' / ')}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        {quick && (
          <Field className='min-w-36 flex-1'>
            <FieldLabel htmlFor='quick-policy-section'>
              {t('Rule type')}
            </FieldLabel>
            <NativeSelect
              id='quick-policy-section'
              value={initialSection}
              onChange={(event) =>
                setInitialSection(event.target.value as Section)
              }
            >
              {sections.map((section) => (
                <NativeSelectOption key={section} value={section}>
                  {t(section)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
        )}
        <Button
          type='button'
          variant='outline'
          disabled={!targets.length}
          onClick={add}
        >
          {t('Add override')}
        </Button>
      </div>
      {overrides.map((o, i) => (
        <div
          key={JSON.stringify([
            o.scope,
            o.line_id,
            o.alias,
            o.channel_id,
            o.model,
          ])}
          className='space-y-3 rounded-lg border p-3'
        >
          <div className='flex flex-wrap justify-between gap-2'>
            <p>
              {t(o.scope)} · {o.line_id} / {o.alias} / {o.channel_id} /{' '}
              {o.model}
            </p>
            <Button
              type='button'
              variant='outline'
              onClick={() =>
                form.setValue(
                  'policies.overrides',
                  overrides.filter((_, n) => n !== i),
                  { shouldDirty: true }
                )
              }
            >
              {t('Remove')}
            </Button>
          </div>
          {sections.map((section) => (
            <details key={section} className='space-y-3'>
              <summary className='cursor-pointer text-sm'>
                {t(section)} ·{' '}
                {t(o[section] ? 'Explicit override' : 'Inherited')}
              </summary>
              <Button
                type='button'
                variant='outline'
                onClick={() => {
                  const next = [...overrides]
                  next[i] = { ...o }
                  if (o[section]) delete next[i][section]
                  else {
                    Object.assign(next[i], {
                      [section]: structuredClone(cfg[section]),
                    })
                  }
                  form.setValue('policies.overrides', next, {
                    shouldDirty: true,
                  })
                }}
              >
                {t(o[section] ? 'Use inherited policy' : 'Copy global policy')}
              </Button>
              {o[section] && (
                <SectionFields
                  prefix={`policies.overrides.${i}.${section}`}
                  value={o[section]}
                />
              )}
            </details>
          ))}
        </div>
      ))}
      <details className='space-y-3'>
        <summary className='cursor-pointer'>
          {t('Shared channel policy')}
        </summary>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Only explicit shared rules can automatically stop a native channel globally. Existing manual stops remain effective.'
          )}
        </p>
        <Button
          type='button'
          variant='outline'
          onClick={() =>
            form.setValue(
              'policies',
              {
                enabled: cfg.policies?.enabled ?? true,
                overrides: cfg.policies?.overrides ?? [],
                shared: cfg.policies?.shared
                  ? null
                  : {
                      quality: structuredClone(cfg.quality),
                      health: structuredClone(cfg.health),
                      recovery: structuredClone(cfg.recovery),
                    },
              },
              { shouldDirty: true }
            )
          }
        >
          {t(
            cfg.policies?.shared ? 'Remove shared policy' : 'Copy global policy'
          )}
        </Button>
        {shared &&
          sections.map((section) => (
            <details key={section}>
              <summary>{t(section)}</summary>
              <SectionFields
                prefix={`policies.shared.${section}`}
                value={shared[section]}
              />
            </details>
          ))}
      </details>
      <Button
        type='button'
        variant='outline'
        disabled={preview.isPending}
        onClick={() => preview.mutate()}
      >
        {t('Preview policy windows')}
      </Button>
      {preview.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Unable to preview policy windows. Check the current draft.')}
        </p>
      )}
      {preview.data &&
        preview.data.snapshot !== JSON.stringify(form.getValues()) && (
          <p role='status' className='text-muted-foreground text-sm'>
            {t(
              'The draft changed after this preview. Preview again before publishing.'
            )}
          </p>
        )}
      {preview.data &&
        preview.data.snapshot === JSON.stringify(form.getValues()) && (
          <div role='status' className='space-y-2 text-sm'>
            <p>
              {t('Policy windows to reset')}:{' '}
              {formatNumber(preview.data.new_window_keys.length)}
            </p>
            <p>
              {t('Existing penalties and manual disables remain effective.')}
            </p>
            <ul className='max-h-40 overflow-auto break-all'>
              {preview.data.new_window_keys.map((key) => (
                <li key={key}>{key}</li>
              ))}
            </ul>
          </div>
        )}
    </section>
  )
}
