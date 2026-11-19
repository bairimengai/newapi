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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import type { Config } from '../types'
import { ConfigInput, ConfigToggle } from './config-fields'

export function ExecutionSettings() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const execution = useWatch({ control: form.control, name: 'execution' })
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <h3 className='font-medium'>{t('Request execution limits')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Retry-After and the total request deadline remain authoritative. Backoff has 20% jitter. Zero concurrency is unlimited; zero queue size disables waiting.'
        )}
      </p>
      {!execution ? (
        <Button
          type='button'
          variant='outline'
          onClick={() =>
            form.setValue(
              'execution',
              {
                retry_base_ms: 0,
                retry_max_ms: 0,
                disable_backoff: false,
                max_inflight_per_channel: 0,
                max_queued_per_channel: 0,
                queue_timeout_ms: 0,
                attempt_timeout_ms: 0,
                first_response_timeout_ms: 0,
                stream_idle_timeout_ms: 0,
              },
              { shouldDirty: true }
            )
          }
        >
          {t('Configure execution limits')}
        </Button>
      ) : (
        <div className='grid gap-3 sm:grid-cols-2'>
          <ConfigInput
            name='execution.retry_base_ms'
            label='Initial retry delay (ms)'
            numeric
            optional
            min={0}
            help='Zero uses 100 milliseconds.'
          />
          <ConfigInput
            name='execution.retry_max_ms'
            label='Maximum retry delay (ms)'
            numeric
            optional
            min={0}
            help='Zero uses 2000 milliseconds.'
          />
          <ConfigToggle
            name='execution.disable_backoff'
            label='Disable retry backoff'
          />
          <ConfigInput
            name='execution.max_inflight_per_channel'
            label='Maximum in-flight calls per channel'
            numeric
            optional
            min={0}
          />
          <ConfigInput
            name='execution.max_queued_per_channel'
            label='Maximum queued calls per channel'
            numeric
            optional
            min={0}
          />
          <ConfigInput
            name='execution.queue_timeout_ms'
            label='Queue timeout (ms)'
            numeric
            optional
            min={0}
            help='Zero uses 1000 milliseconds.'
          />
          <ConfigInput
            name='execution.attempt_timeout_ms'
            label='Attempt timeout (ms)'
            numeric
            optional
            min={0}
            help='Zero retains native and total request timeout rules.'
          />
          <ConfigInput
            name='execution.first_response_timeout_ms'
            label='First response timeout (ms)'
            numeric
            optional
            min={0}
            help='Zero retains native and total request timeout rules.'
          />
          <ConfigInput
            name='execution.stream_idle_timeout_ms'
            label='Stream idle timeout (ms)'
            numeric
            optional
            min={0}
            help='Zero retains native and total request timeout rules.'
          />
        </div>
      )}
    </section>
  )
}
