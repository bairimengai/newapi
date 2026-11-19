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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { FormProvider, useForm } from 'react-hook-form'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConfigEditor } from '../components/config-editor'
import { StringListInput } from '../components/config-fields'
import { LineEditor } from '../components/line-editor'
import { configSchema, type Config } from '../types'

function configFixture(): Config {
  return {
    routing: {
      lines: [
        {
          id: 'daily',
          version: 1,
          enabled: true,
          fallbacks: [],
          pools: [
            {
              alias: 'a',
              mode: 'sequential',
              channels: [
                {
                  id: 1,
                  enabled: true,
                  priority: 10,
                  weight: 3,
                  model_mode: 'rotate',
                  models: [
                    { name: 'model-one', enabled: true },
                    { name: 'model-two', enabled: true },
                  ],
                },
              ],
            },
          ],
          budget: {
            candidate: 2,
            channel: 3,
            line: 4,
            total: 6,
            timeout_ms: 120000,
          },
        },
      ],
      bindings: { global: 'daily', groups: {}, tokens: {} },
    },
    quality: {
      min_output_tokens: 0,
      max_output_tokens: 0,
      allow_estimated_tokens: false,
      unknown_usage: 'observe',
      require_text: false,
      empty_is_failure: true,
    },
    health: {
      window_seconds: 600,
      min_samples: 20,
      max_samples: 100,
      comparison: 'success_below',
      success_threshold: 0.8,
      failure_threshold: 0.2,
      instant_failure: false,
      action: 'disable',
      scope: 'model',
    },
    recovery: {
      enabled: false,
      interval_seconds: 300,
      attempts: 3,
      successes: 2,
      consecutive: true,
      timezone: 'Asia/Shanghai',
      start_hour: 0,
      end_hour: 24,
      timeout_seconds: 30,
    },
    notifications: { enabled: false, recipients: [], max_retries: 5 },
  }
}

const nativeChannels = [
  {
    id: 1,
    name: 'Primary',
    status: 1,
    models: 'model-one,model-two',
    group: 'default',
  },
]

describe('line configuration editing', () => {
  it('keeps a removed line binding visible as a missing reference instead of showing native routing', async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={client}>
        <ConfigEditor
          snapshot={{ revision: 7, config: configFixture() }}
          channels={nativeChannels}
          onSaved={vi.fn()}
        />
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('button', { name: 'Remove line' }))
    await user.click(screen.getByRole('tab', { name: 'Bindings' }))
    expect(screen.getByLabelText('Global default line')).toHaveValue('daily')
    expect(
      screen.getByRole('option', { name: 'daily (Missing line)' })
    ).toBeInTheDocument()
    client.clear()
  })
  it('moves explicitly selected upstream models without changing the alias or retry budget', async () => {
    const onSubmit = vi.fn()
    function Harness() {
      const form = useForm<Config>({ defaultValues: configFixture() })
      return (
        <FormProvider {...form}>
          <form onSubmit={form.handleSubmit(onSubmit)}>
            <LineEditor channels={nativeChannels} />
            <button type='submit'>Submit test form</button>
          </form>
        </FormProvider>
      )
    }
    const user = userEvent.setup()
    render(<Harness />)
    const skipFailed = screen.getByRole('checkbox', {
      name: 'Skip failed models across channels for this request',
    })
    expect(skipFailed).not.toBeChecked()
    await user.click(skipFailed)
    expect(
      screen.getAllByRole('button', { name: 'Move model up' })[0]
    ).toBeDisabled()
    await user.click(
      screen.getAllByRole('button', { name: 'Move model down' })[0]
    )
    expect(
      screen
        .getAllByLabelText('Upstream model name')
        .map((element) => (element as HTMLInputElement).value)
    ).toEqual(['model-two', 'model-one'])
    await user.click(screen.getByRole('button', { name: 'Submit test form' }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    const submitted = onSubmit.mock.calls[0][0] as Config
    expect(configSchema.parse(submitted).routing.lines[0].skip_failed_models).toBe(
      true
    )
    expect(submitted.routing.lines[0].pools[0].alias).toBe('a')
    expect(
      submitted.routing.lines[0].pools[0].channels[0].models.map(
        (model) => model.name
      )
    ).toEqual(['model-two', 'model-one'])
    expect(submitted.routing.lines[0].budget.total).toBe(6)
  })

  it('keeps the separator while typing several email recipients and normalizes on blur', async () => {
    const changed = vi.fn()
    function Harness() {
      const [values, setValues] = useState<string[]>([])
      return (
        <>
          <label htmlFor='recipients'>Recipients</label>
          <StringListInput
            id='recipients'
            value={values}
            onChange={(value) => {
              setValues(value)
              changed(value)
            }}
            multiline
          />
        </>
      )
    }
    const user = userEvent.setup()
    render(<Harness />)
    const input = screen.getByLabelText('Recipients')
    await user.type(input, 'first@example.com{Enter}second@example.com')
    expect(input).toHaveValue('first@example.com\nsecond@example.com')
    fireEvent.blur(input)
    expect(changed).toHaveBeenLastCalledWith([
      'first@example.com',
      'second@example.com',
    ])
  })

  it('rejects duplicate line IDs and impossible recovery success counts', () => {
    const config = configFixture()
    config.routing.lines.push(structuredClone(config.routing.lines[0]))
    config.recovery.successes = 4
    const result = configSchema.safeParse(config)
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues.map((issue) => issue.message)).toEqual(
        expect.arrayContaining([
          'Line IDs must be unique',
          'Required successes cannot exceed probe attempts',
        ])
      )
    }
  })

  it('preserves exact upstream model names and rejects surrounding whitespace', () => {
    const config = configFixture()
    config.routing.lines[0].pools[0].channels[0].models[0].name = 'Model-A'
    expect(
      configSchema.parse(config).routing.lines[0].pools[0].channels[0].models[0]
        .name
    ).toBe('Model-A')
    config.routing.lines[0].pools[0].channels[0].models[0].name = ' Model-A '
    expect(configSchema.safeParse(config).success).toBe(false)
  })

  it('retains edited values when switching editor tabs and publishes only after preview with its loaded revision', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: ['daily / a'], warnings: [] } },
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { revision: 8, config: configFixture() } },
    })
    const saved = vi.fn()
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={client}>
        <ConfigEditor
          snapshot={{ revision: 7, config: configFixture() }}
          channels={nativeChannels}
          onSaved={saved}
        />
      </QueryClientProvider>
    )
    await user.clear(screen.getByLabelText('Public model alias'))
    await user.type(
      screen.getByLabelText('Public model alias'),
      'editing-alias'
    )
    await user.click(screen.getByRole('tab', { name: 'Bindings' }))
    await user.click(screen.getByRole('tab', { name: 'Lines and models' }))
    expect(screen.getByLabelText('Public model alias')).toHaveValue(
      'editing-alias'
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/preview',
      expect.objectContaining({ config: expect.any(Object) })
    )
    expect(put).not.toHaveBeenCalled()
    expect(
      screen.getByRole('button', { name: 'Publish configuration' })
    ).toBeDisabled()
    await user.type(
      screen.getByLabelText('Change reason'),
      'Model routing update'
    )
    await user.click(
      screen.getByRole('button', { name: 'Publish configuration' })
    )
    await waitFor(() => expect(saved).toHaveBeenCalled())
    expect(put).toHaveBeenCalledWith(
      '/api/line-manager/config',
      expect.objectContaining({
        expected_revision: 7,
        note: 'Model routing update',
      })
    )
    client.clear()
  })

  it('does not report success or discard the preview when publishing rejects a stale revision', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: false,
        message: 'configuration changed; reload before publishing',
      },
    })
    const saved = vi.fn()
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={client}>
        <ConfigEditor
          snapshot={{ revision: 7, config: configFixture() }}
          channels={nativeChannels}
          onSaved={saved}
        />
      </QueryClientProvider>
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    await user.type(screen.getByLabelText('Change reason'), 'Stale test')
    await user.click(
      screen.getByRole('button', { name: 'Publish configuration' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Publish configuration' })
      ).toBeEnabled()
    )
    expect(saved).not.toHaveBeenCalled()
    expect(
      screen.getByRole('dialog', { name: 'Review configuration impact' })
    ).toBeInTheDocument()
    client.clear()
  })
})
