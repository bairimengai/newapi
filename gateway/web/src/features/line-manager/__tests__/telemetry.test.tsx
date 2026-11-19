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
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { exportTraces } from '../api'
import { ChannelLineImpact } from '../components/channel-line-impact'
import { HealthPanel } from '../components/health-panel'
import { TracePanel } from '../components/trace-panel'
import type { Trace } from '../types'

function renderQuery(children: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(<QueryClientProvider client={client}>{children}</QueryClientProvider>)
  return client
}

describe('routing investigation and actions', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('applies time, user, token and error filters to both search and authenticated CSV export', async () => {
    const createObjectURL = vi.fn(() => 'blob:trace-export')
    vi.stubGlobal(
      'URL',
      class extends URL {
        static createObjectURL = createObjectURL
        static revokeObjectURL = vi.fn()
      }
    )
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(
      () => undefined
    )
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) =>
      String(url).endsWith('/export')
        ? {
            data: '\uFEFF"request_id"\r\n"request-one"\r\n',
            headers: { 'content-type': 'text/csv; charset=utf-8' },
          }
        : { data: { success: true, data: { items: [], total: 0 } } }
    )
    const client = renderQuery(<TracePanel />)
    const user = userEvent.setup()
    await user.type(screen.getByLabelText('User ID'), '9')
    await user.type(screen.getByLabelText('Token ID'), '12')
    await user.type(screen.getByLabelText('Error code'), 'upstream_error')
    await user.click(screen.getByRole('button', { name: 'Date Range' }))
    fireEvent.change(screen.getByLabelText('Start Time'), {
      target: { value: '2026-11-18T00:00:00' },
    })
    fireEvent.change(screen.getByLabelText('End Time'), {
      target: { value: '2026-11-19T00:00:00' },
    })
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await user.click(screen.getByRole('button', { name: 'Search' }))
    const expected = {
      user_id: '9',
      token_id: '12',
      error_code: 'upstream_error',
      start_time: new Date('2026-11-18T00:00:00').getTime() / 1000,
      end_time: new Date('2026-11-19T00:00:00').getTime() / 1000,
    }
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/line-manager/traces',
        expect.objectContaining({ params: expect.objectContaining(expected) })
      )
    )
    await user.click(
      screen.getByRole('button', { name: 'Export current results' })
    )
    await waitFor(() => expect(createObjectURL).toHaveBeenCalledOnce())
    expect(get).toHaveBeenCalledWith(
      '/api/line-manager/traces/export',
      expect.objectContaining({
        params: expect.objectContaining(expected),
        responseType: 'text',
      })
    )
    client.clear()
  })

  it('rejects a non-CSV response instead of downloading an error document', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: '{"success":false}',
      headers: { 'content-type': 'application/json' },
    })
    await expect(exportTraces({})).rejects.toThrow(
      'The server did not return a CSV export'
    )
  })
  it('shows zero-millisecond timing and non-applicable first text separately, with every failed attempt', async () => {
    const trace: Trace = {
      id: 'request-one',
      created_at: 1700000000,
      user_id: 1,
      token_id: 2,
      alias: 'a',
      line_id: 'daily',
      revision: 3,
      success: true,
      status: 'success',
      quality: 'failure',
      attempts_count: 2,
      failures_count: 1,
      first_packet_ms: 0,
      first_text_ms: null,
      complete_ms: 80,
      input_tokens: 10,
      output_tokens: 5,
      usage_source: 'upstream',
      response_written: true,
      error: '',
      attempts: [
        {
          number: 1,
          channel_id: 1,
          model: 'upstream-one',
          line_id: 'daily',
          success: false,
          status: 503,
          error: 'provider maintenance',
          error_code: 'upstream_unavailable',
          elapsed_ms: 30,
          first_packet_ms: 0,
          first_text_ms: null,
          input_tokens: 0,
          output_tokens: 0,
          usage_source: 'unknown',
          response_written: false,
          quality: 'error',
        },
        {
          number: 2,
          channel_id: 2,
          model: 'upstream-two',
          line_id: 'daily',
          success: true,
          status: 200,
          error: '',
          error_code: '',
          elapsed_ms: 50,
          first_packet_ms: 0,
          first_text_ms: null,
          input_tokens: 10,
          output_tokens: 5,
          usage_source: 'upstream',
          response_written: true,
          quality: 'failure',
          quality_reason: 'output_tokens_below_minimum',
        },
      ],
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: String(url).endsWith('/traces/request-one')
          ? trace
          : { items: [trace], total: 1 },
      },
    }))
    const client = renderQuery(<TracePanel />)
    const user = userEvent.setup()
    expect(await screen.findByText('Quality check failed')).toBeVisible()
    expect(
      screen.getByRole('cell', {
        name: 'Request succeeded Quality check failed',
      })
    ).toBeVisible()
    await user.click(await screen.findByRole('button', { name: 'request-one' }))
    await screen.findByText('provider maintenance')
    expect(screen.getByText('output_tokens_below_minimum')).toBeVisible()
    expect(
      screen.getByText('Channel #1 · Upstream request model · upstream-one')
    ).toBeInTheDocument()
    expect(
      screen.getByText('Channel #2 · Upstream request model · upstream-two')
    ).toBeInTheDocument()
    expect(screen.getAllByText('Not applicable').length).toBeGreaterThan(0)
    expect(screen.getAllByText('0 ms').length).toBeGreaterThan(0)
    expect(screen.queryByText('0 / 0')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy diagnostic summary' })
    ).toBeInTheDocument()
    const clipboard = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue()
    await user.click(
      screen.getByRole('button', { name: 'Copy diagnostic summary' })
    )
    await waitFor(() => expect(clipboard).toHaveBeenCalledOnce())
    expect(JSON.parse(clipboard.mock.calls[0][0])).toMatchObject({
      request_id: 'request-one',
      attempts: [
        { channel_id: 1, input_tokens: null },
        { channel_id: 2, input_tokens: 10 },
      ],
    })
    expect(
      screen.getByText(
        'Response bytes were already sent. The gateway cannot safely replay this attempt.'
      )
    ).toBeInTheDocument()
    client.clear()
  })

  it('requires a reason before forcing a candidate and sends the chosen duration', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [
          {
            key: '1:model-a',
            channel_id: 1,
            model: 'model-a',
            status: 'disabled',
            epoch: 2,
            samples: 20,
            failures: 8,
            success_rate: 0.6,
            updated_at: 1700000000,
            reason: 'failure ratio',
            force_until: 0,
            next_probe: 0,
          },
        ],
      },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: null } })
    const client = renderQuery(<HealthPanel />)
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: 'Force enable' })
    )
    expect(screen.getByRole('button', { name: 'Apply action' })).toBeDisabled()
    await user.type(
      screen.getByLabelText('Operation reason'),
      'Upstream recovered'
    )
    await user.clear(screen.getByLabelText('Force enable duration (seconds)'))
    await user.type(
      screen.getByLabelText('Force enable duration (seconds)'),
      '120'
    )
    await user.click(screen.getByRole('button', { name: 'Apply action' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/api/line-manager/states/action', {
        key: '1:model-a',
        action: 'force',
        duration_seconds: 120,
        reason: 'Upstream recovered',
      })
    )
    client.clear()
  })

  it('lists impacted lines and only remaining explicitly configured alternatives for a native channel operation', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          revision: 2,
          config: {
            routing: {
              lines: [
                {
                  id: 'daily',
                  pools: [
                    {
                      alias: 'a',
                      channels: [
                        { id: 1, enabled: true },
                        { id: 2, enabled: true },
                        { id: 3, enabled: false },
                      ],
                    },
                  ],
                },
              ],
            },
          },
        },
      },
    })
    const client = renderQuery(<ChannelLineImpact channelIds={[1]} />)
    expect(await screen.findByText('daily / a / #1 → #2')).toBeInTheDocument()
    expect(screen.queryByText(/→ #3/)).not.toBeInTheDocument()
    client.clear()
  })
})
