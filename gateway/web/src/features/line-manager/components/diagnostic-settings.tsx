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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { Config } from '../types'
import { ConfigInput, ConfigToggle } from './config-fields'

export function DiagnosticSettings() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const probes = useWatch({ control: form.control, name: 'probes' })
  const diagnostics = useWatch({ control: form.control, name: 'diagnostics' })
  const preview = useMutation({
    mutationFn: async () =>
      requireServerSuccess(
        (
          await api.post(
            '/api/line-manager/diagnostics/preview',
            form.getValues('diagnostics') ?? {}
          )
        ).data
      ).data as {
        details: number
        summaries: number
        probe_tasks?: number
        notification_cases?: number
        health_windows?: number
        maintenance_runs?: number
      },
  })
  return (
    <section className='space-y-4 rounded-lg border p-4'>
      <h3 className='font-medium'>
        {t('Probe budgets and diagnostic retention')}
      </h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Probe usage is separate from user traffic. Unknown usage keeps its reservation. A configured cost ceiling blocks probes when a safe cost bound cannot be proved.'
        )}
      </p>
      <Button
        type='button'
        variant='outline'
        onClick={() => {
          const currentProbes = form.getValues('probes')
          const currentDiagnostics = form.getValues('diagnostics')
          if (currentProbes) {
            form.setValue(
              'probes',
              {
                ...currentProbes,
                timezone:
                  currentProbes.timezone === ''
                    ? 'Asia/Shanghai'
                    : currentProbes.timezone,
                max_output_tokens:
                  currentProbes.max_output_tokens === 0
                    ? 64
                    : currentProbes.max_output_tokens,
                input_token_reserve:
                  currentProbes.input_token_reserve === 0
                    ? 4096
                    : currentProbes.input_token_reserve,
              },
              { shouldDirty: true }
            )
          } else {
            form.setValue(
              'probes',
              {
                timezone: 'Asia/Shanghai',
                daily_calls: 1000,
                daily_tokens: 0,
                daily_cost_micros: 0,
                target_daily_calls: 100,
                target_daily_tokens: 0,
                target_daily_cost_micros: 0,
                max_output_tokens: 64,
                input_token_reserve: 4096,
              },
              { shouldDirty: true }
            )
          }
          if (currentDiagnostics) {
            form.setValue(
              'diagnostics',
              {
                ...currentDiagnostics,
                detail_days:
                  currentDiagnostics.detail_days === 0
                    ? 30
                    : currentDiagnostics.detail_days,
                summary_days:
                  currentDiagnostics.summary_days === 0
                    ? 90
                    : currentDiagnostics.summary_days,
                batch_size:
                  currentDiagnostics.batch_size === 0
                    ? 500
                    : currentDiagnostics.batch_size,
              },
              { shouldDirty: true }
            )
          } else {
            form.setValue(
              'diagnostics',
              {
                enabled: false,
                detail_days: 30,
                summary_days: 90,
                batch_size: 500,
              },
              { shouldDirty: true }
            )
          }
        }}
      >
        {t('Initialize missing defaults')}
      </Button>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Fill only default-valued probe and retention fields. Existing budgets and the expiry switch stay unchanged.'
        )}
      </p>
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
        {probes && (
          <>
            <ConfigInput
              name='probes.daily_cost_micros'
              label='Daily probe cost ceiling (micros)'
              numeric
              min={0}
              help='A positive cost ceiling requires a valid supplier-agreed per-call cap for every probe target. Missing or expired contracts pause probes.'
            />
            <ConfigInput
              name='probes.target_daily_cost_micros'
              label='Per-target probe cost ceiling (micros)'
              numeric
              min={0}
              help='A positive cost ceiling requires a valid supplier-agreed per-call cap for every probe target. Missing or expired contracts pause probes.'
            />
            <ConfigInput
              name='probes.timezone'
              label='Budget timezone'
              help='Leave empty to use Asia/Shanghai.'
            />
            <ConfigInput
              name='probes.daily_calls'
              label='Daily probe calls'
              help='Zero means no limit for this budget. Other configured limits still apply.'
              numeric
              min={0}
            />
            <ConfigInput
              name='probes.daily_tokens'
              label='Daily probe tokens'
              help='Zero means no limit for this budget. Other configured limits still apply.'
              numeric
              min={0}
            />
            <ConfigInput
              name='probes.target_daily_calls'
              label='Daily calls per target'
              help='Zero means no limit for this budget. Other configured limits still apply.'
              numeric
              min={0}
            />
            <ConfigInput
              name='probes.target_daily_tokens'
              label='Daily tokens per target'
              help='Zero means no limit for this budget. Other configured limits still apply.'
              numeric
              min={0}
            />
            <ConfigInput
              name='probes.max_output_tokens'
              label='Probe output token cap'
              help='Zero uses the server default of 64 output tokens.'
              numeric
              min={0}
              max={4096}
            />
            <ConfigInput
              name='probes.input_token_reserve'
              label='Probe input token reserve'
              help='Zero uses the server default of 4096 reserved input tokens.'
              numeric
              min={0}
            />
          </>
        )}
        {diagnostics && (
          <>
            <ConfigInput
              name='diagnostics.probe_days'
              label='Probe task retention (days)'
              numeric
              optional
              min={0}
              max={3650}
              help='Zero or empty keeps this evidence indefinitely. Tasks with unknown budget usage are preserved.'
            />
            <ConfigInput
              name='diagnostics.notification_days'
              label='Resolved notification retention (days)'
              numeric
              optional
              min={0}
              max={3650}
              help='Zero or empty keeps this evidence indefinitely. Open cases and pending deliveries are preserved.'
            />
            <ConfigInput
              name='diagnostics.health_window_days'
              label='Health window history retention (days)'
              numeric
              optional
              min={0}
              max={3650}
              help='Zero or empty keeps this history indefinitely.'
            />
            <ConfigInput
              name='diagnostics.maintenance_days'
              label='Maintenance history retention (days)'
              numeric
              optional
              min={0}
              max={3650}
              help='Zero or empty keeps this history indefinitely.'
            />
            <ConfigInput
              name='diagnostics.detail_days'
              label='Detail retention (days)'
              help='Zero uses the server default of 30 days.'
              numeric
              min={0}
            />
            <ConfigInput
              name='diagnostics.summary_days'
              label='Summary retention (days)'
              help='Zero uses the server default of 90 days.'
              numeric
              min={0}
            />
            <ConfigInput
              name='diagnostics.batch_size'
              label='Cleanup batch size'
              help='Zero uses the server default of 500 records per batch.'
              numeric
              min={0}
              max={2000}
            />
            <ConfigToggle
              name='diagnostics.enabled'
              label='Enable diagnostic expiry'
            />
          </>
        )}
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Expiry follows each configured evidence retention period. Native bills, configuration versions, active health states and unresolved evidence are preserved. Disabling expiry pauses future batches.'
        )}
      </p>
      <Button
        type='button'
        variant='outline'
        onClick={() => preview.mutate()}
        disabled={preview.isPending}
      >
        {t('Preview retention impact')}
      </Button>
      {preview.data && (
        <p role='status'>
          {t('Attempt details')}: {preview.data.details} ·{' '}
          {t('Request summaries')}: {preview.data.summaries}
          {' · '}
          {t('Probe tasks')}: {preview.data.probe_tasks ?? 0}
          {' · '}
          {t('Notification cases')}: {preview.data.notification_cases ?? 0}
          {' · '}
          {t('Health windows')}: {preview.data.health_windows ?? 0}
          {' · '}
          {t('Maintenance runs')}: {preview.data.maintenance_runs ?? 0}
        </p>
      )}
      {preview.isError && (
        <p role='alert'>
          {t('Unable to preview retention. Check the retention settings.')}
        </p>
      )}
    </section>
  )
}
