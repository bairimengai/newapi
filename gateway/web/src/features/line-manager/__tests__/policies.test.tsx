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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConfigEditor } from '../components/config-editor'
import { HealthPanel } from '../components/health-panel'
import { configFixture, nativeChannels } from './fixtures'

function upgradedZeroConfig() {
  const config = configFixture()
  config.probes = {
    timezone: '',
    daily_calls: 0,
    daily_tokens: 0,
    daily_cost_micros: 0,
    target_daily_calls: 0,
    target_daily_tokens: 0,
    target_daily_cost_micros: 0,
    max_output_tokens: 0,
    input_token_reserve: 0,
  }
  config.diagnostics = {
    enabled: false,
    detail_days: 0,
    summary_days: 0,
    batch_size: 0,
  }
  return config
}

const clients: QueryClient[] = []
function client() {
  const value = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(value)
  return value
}
afterEach(() => {
  for (const value of clients) value.clear()
  clients.length = 0
})

describe('scoped health policy administration', () => {
  it('preserves partial execution defaults when opening the policy form and previewing an existing configuration', async () => {
    const config = configFixture()
    config.execution = { retry_base_ms: 0 }
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    render(
      <QueryClientProvider client={client()}>
        <ConfigEditor
          snapshot={{ revision: 3, config }}
          channels={nativeChannels}
          onSaved={vi.fn()}
        />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('tab', { name: 'Health and recovery policies' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/line-manager/preview',
        expect.objectContaining({
          config: expect.objectContaining({
            execution: expect.objectContaining({ retry_base_ms: 0 }),
          }),
        })
      )
    )
    const sent = post.mock.calls.find(
      (call) => call[0] === '/api/line-manager/preview'
    )?.[1] as { config: { execution: { retry_max_ms?: number } } }
    expect(sent.config.execution.retry_max_ms).toBeUndefined()
  })
  it('publishes an upgraded zero-valued configuration without rewriting routing or unlimited probe budgets', async () => {
    const config = upgradedZeroConfig()
    const saved = vi.fn()
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { revision: 4, config } },
    })
    render(
      <QueryClientProvider client={client()}>
        <ConfigEditor
          snapshot={{ revision: 3, config }}
          channels={nativeChannels}
          onSaved={saved}
        />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('tab', { name: 'Health and recovery policies' })
    )
    for (const label of [
      'Probe output token cap',
      'Probe input token reserve',
      'Detail retention (days)',
      'Summary retention (days)',
      'Cleanup batch size',
    ]) {
      expect(screen.getByRole('spinbutton', { name: label })).toHaveValue(0)
      expect(screen.getByRole('spinbutton', { name: label })).toBeValid()
    }
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    await user.type(
      screen.getByLabelText('Change reason'),
      'Review upgraded configuration'
    )
    await user.click(
      screen.getByRole('button', { name: 'Publish configuration' })
    )
    await waitFor(() => expect(saved).toHaveBeenCalledOnce())
    expect(put).toHaveBeenCalledWith(
      '/api/line-manager/config',
      expect.objectContaining({
        expected_revision: 3,
        config: expect.objectContaining({
          routing: config.routing,
          probes: config.probes,
          diagnostics: config.diagnostics,
        }),
      })
    )
  })

  it('materializes safe zero defaults only after clicking initialize and preserves disabled expiry and unlimited budgets', async () => {
    const config = upgradedZeroConfig()
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    render(
      <QueryClientProvider client={client()}>
        <ConfigEditor
          snapshot={{ revision: 3, config }}
          channels={nativeChannels}
          onSaved={vi.fn()}
        />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('tab', { name: 'Health and recovery policies' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Initialize missing defaults' })
    )
    expect(screen.getByLabelText('Budget timezone')).toHaveValue(
      'Asia/Shanghai'
    )
    expect(
      screen.getByRole('spinbutton', { name: 'Probe output token cap' })
    ).toHaveValue(64)
    expect(
      screen.getByRole('spinbutton', { name: 'Probe input token reserve' })
    ).toHaveValue(4096)
    expect(
      screen.getByRole('spinbutton', { name: 'Detail retention (days)' })
    ).toHaveValue(30)
    expect(
      screen.getByRole('spinbutton', { name: 'Summary retention (days)' })
    ).toHaveValue(90)
    expect(
      screen.getByRole('spinbutton', { name: 'Cleanup batch size' })
    ).toHaveValue(500)
    expect(
      screen.getByRole('spinbutton', { name: 'Daily probe calls' })
    ).toHaveValue(0)
    expect(
      screen.getByRole('spinbutton', { name: 'Daily calls per target' })
    ).toHaveValue(0)
    expect(
      screen.getByRole('checkbox', { name: 'Enable diagnostic expiry' })
    ).not.toBeChecked()
    expect(post).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/preview',
      expect.objectContaining({
        config: expect.objectContaining({
          routing: config.routing,
          probes: {
            ...config.probes,
            timezone: 'Asia/Shanghai',
            max_output_tokens: 64,
            input_token_reserve: 4096,
          },
          diagnostics: {
            enabled: false,
            detail_days: 30,
            summary_days: 90,
            batch_size: 500,
          },
        }),
      })
    )
  })

  it.each([
    ['Enable', 'enable-auto', 'enabled', 'Enabled'],
    ['Probe', 'probe-auto', 'queued', 'Probes queued'],
  ])(
    '%s targets only filtered automatic disables and reports partial outcomes',
    async (action, endpoint, field, verb) => {
      const row = {
        status: 'disabled',
        auto_disabled: true,
        channel_id: 1,
        model: 'm',
        epoch: 3,
        samples: 0,
        failures: 0,
        reason: '',
        updated_at: 0,
        next_probe: 0,
        force_until: 0,
      }
      const data = [
        { ...row, key: 'pick-first' },
        { ...row, key: 'pick-stale' },
        { ...row, key: 'pick-error' },
        { ...row, key: 'other-auto' },
        { ...row, key: 'pick-manual', auto_disabled: false },
        { ...row, key: 'pick-available', status: 'available' },
        { ...row, key: 'pick-legacy', auto_disabled: undefined },
      ]
      vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data } })
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValueOnce({
          data: { success: true, data: { [field]: true } },
        })
        .mockResolvedValueOnce({
          data: { success: true, data: { [field]: false } },
        })
        .mockRejectedValueOnce(new Error('offline'))
      render(
        <QueryClientProvider client={client()}>
          <HealthPanel />
        </QueryClientProvider>
      )
      const user = userEvent.setup()
      await user.type(await screen.findByRole('textbox'), 'pick')
      await user.click(
        screen.getByRole('button', {
          name: `${action} filtered auto-disabled items (3)`,
        })
      )
      expect(
        await screen.findByText(`${verb} 1, skipped 1, failed 1.`)
      ).toBeVisible()
      expect(post.mock.calls).toEqual(
        ['pick-first', 'pick-stale', 'pick-error'].map((key) => [
          `/api/line-manager/states/${endpoint}`,
          { key, epoch: 3 },
        ])
      )
    }
  )

  it('probes every disabled target across filters and only disables selected rows', async () => {
    const data = [
      { key: 'hidden-auto', status: 'disabled', auto_disabled: true },
      { key: 'visible-manual', status: 'disabled', auto_disabled: false },
      { key: 'visible-up', status: 'available' },
      { key: 'visible-lower', status: 'deprioritized' },
    ].map((row) => ({
      ...row,
      channel_id: 1,
      model: 'm',
      epoch: 7,
      samples: 0,
      failures: 0,
    }))
    vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data } })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({
        data: { success: true, data: { queued: true, disabled: true } },
      })
    render(
      <QueryClientProvider client={client()}>
        <HealthPanel />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.type(await screen.findByRole('textbox'), 'visible')
    await user.click(
      screen.getByRole('button', { name: 'Probe all disabled targets (2)' })
    )
    await screen.findByText('Probes queued 2, skipped 0, failed 0.')
    expect(post.mock.calls).toEqual(
      ['hidden-auto', 'visible-manual'].map((key) => [
        '/api/line-manager/states/probe-disabled',
        { key, epoch: 7 },
      ])
    )
    post.mockClear()
    await user.click(
      screen.getByRole('checkbox', { name: 'Select visible-up' })
    )
    await user.click(
      screen.getByRole('checkbox', { name: 'Select visible-lower' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Disable selected (2)' })
    )
    await screen.findByText('Disabled 2, skipped 0, failed 0.')
    expect(post.mock.calls).toEqual(
      ['visible-up', 'visible-lower'].map((key) => [
        '/api/line-manager/states/disable-selected',
        { key, epoch: 7 },
      ])
    )
  })

  it('shows a line scope and uses its effective sample threshold instead of the global threshold', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [
          {
            key: 'route_line:opaque-key',
            scope: 'route_line',
            line_id: 'long-writing',
            alias: '',
            channel_id: 0,
            model: '',
            effective_min_samples: 3,
            status: 'healthy',
            samples: 5,
            failures: 1,
            success_rate: 0.8,
            epoch: 1,
            updated_at: 1700000000,
            reason: '',
            force_until: 0,
            next_probe: 0,
          },
        ],
      },
    })
    render(
      <QueryClientProvider client={client()}>
        <HealthPanel minSamples={20} />
      </QueryClientProvider>
    )
    expect(await screen.findByText('long-writing')).toBeVisible()
    expect(
      screen.queryByText(
        'Below minimum sample count; ratio thresholds are not active yet.'
      )
    ).not.toBeInTheDocument()
    expect(screen.queryByText('#0 / Whole channel')).not.toBeInTheDocument()
  })

  it('creates a valid shared policy from a legacy configuration and previews rule windows without publishing', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          new_window_keys: ['route_line:sample'],
          penalties_preserved: true,
        },
      },
    })
    const put = vi.spyOn(api, 'put')
    render(
      <QueryClientProvider client={client()}>
        <ConfigEditor
          snapshot={{ revision: 3, config: configFixture() }}
          channels={nativeChannels}
          onSaved={vi.fn()}
        />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('tab', { name: 'Health and recovery policies' })
    )
    const policies = screen.getByRole('region', {
      name: 'Scoped health policies',
    })
    await user.click(within(policies).getByText('Shared channel policy'))
    await user.click(
      within(policies).getByRole('button', { name: 'Copy global policy' })
    )
    expect(
      within(policies).getByRole('checkbox', { name: 'Enable scoped policies' })
    ).toBeChecked()
    await user.click(
      within(policies).getByRole('button', { name: 'Preview policy windows' })
    )
    await waitFor(() =>
      expect(within(policies).getByText('route_line:sample')).toBeVisible()
    )
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/policies/preview',
      expect.objectContaining({
        config: expect.objectContaining({
          policies: expect.objectContaining({
            enabled: true,
            shared: expect.objectContaining({
              health: expect.objectContaining({ min_samples: 20 }),
            }),
          }),
        }),
      })
    )
    expect(put).not.toHaveBeenCalled()
  })
})
