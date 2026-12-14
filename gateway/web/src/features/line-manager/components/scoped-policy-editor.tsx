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
import { useFormContext, useWatch, type FieldPath } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { Config } from '../types'
import { ConfigInput, ConfigSelect, ConfigToggle } from './config-fields'
import { PolicyWorkspace } from './policy-workspace'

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
  action: ['disable', 'deprioritize', 'observe'],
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
        if (
          ['mode', 'coverage_mode', 'successes', 'consecutive'].includes(key)
        ) {
          return null
        }
        if (key === 'scope') {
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

export function ScopedPolicyEditor() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const cfg = useWatch({ control: form.control }) as Config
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
        {t('Automatic health penalties apply only to individual candidate models.')}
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
      <PolicyWorkspace
        fields={(prefix, value) => (
          <SectionFields prefix={prefix} value={value} />
        )}
      />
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
                ...cfg.policies,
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
