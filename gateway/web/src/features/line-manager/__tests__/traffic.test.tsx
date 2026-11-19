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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getTraffic } from '../api'
import { TrafficPanel } from '../components/traffic-panel'
import { nativeChannels } from './fixtures'

const snapshot = {
  inflight: 13,
  queued: 2,
  requests_last_minute: 31,
  redistribution_supported: true,
  channels: [
    { channel_id: 1, inflight: 8, queued: 2 },
    { channel_id: 5, inflight: 5, queued: 0 },
  ],
}
function renderPanel(onSettings = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <TrafficPanel channels={nativeChannels} onSettings={onSettings} />
    </QueryClientProvider>
  )
}

describe('channel traffic and queue redistribution', () => {
  it('shows recent request volume, gateway counters and idle queue actions', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: snapshot },
    })
    const settings = vi.fn()
    renderPanel(settings)
    expect(await screen.findByText('31')).toBeVisible()
    expect(screen.getByText('13')).toBeVisible()
    const idle = screen.getByText('#5').closest('li')!
    expect(within(idle).getByRole('button')).toBeDisabled()
    await userEvent.click(
      screen.getByRole('button', { name: 'Queue settings' })
    )
    expect(settings).toHaveBeenCalledOnce()
  })

  it('requires confirmation and reports the actual number signaled', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: snapshot },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: { signaled: 1 } } })
    renderPanel()
    const user = userEvent.setup()
    const row = (await screen.findByText('Primary')).closest('li')!
    await user.click(within(row).getByRole('button'))
    expect(post).not.toHaveBeenCalled()
    await user.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Redistribute queue',
      })
    )
    expect(await screen.findByText(/signals sent: 1/)).toBeVisible()
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/channels/1/redistribute'
    )
  })

  it('disables redistribution on a cluster even for nonempty queues', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { ...snapshot, redistribution_supported: false },
      },
    })
    renderPanel()
    expect(
      await screen.findByText(
        'Queue redistribution is available on single-instance gateways.'
      )
    ).toBeVisible()
    expect(
      screen
        .getAllByRole('button', { name: 'Redistribute queue' })
        .every((button) => button.hasAttribute('disabled'))
    ).toBe(true)
  })

  it('uses real legacy counts on 404, preserves unknown counts and periodically rechecks support', async () => {
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (String(url).endsWith('/traffic')) throw { response: { status: 404 } }
      const data = String(url).endsWith('/diagnostics')
        ? {
            execution: {
              admission_available: false,
              limited_channel_inflight: null,
              channel_queued: null,
            },
          }
        : { total: 37 }
      return { data: { success: true, data } }
    })
    const result = await getTraffic()
    expect(result).toMatchObject({
      requests_last_minute: 37,
      inflight: null,
      queued: null,
      channels: null,
      redistribution_supported: false,
    })
    expect(result.retry_capability_at!).toBeGreaterThan(Date.now())
    await getTraffic(result.retry_capability_at)
    expect(
      get.mock.calls.filter(([url]) => String(url).endsWith('/traffic'))
    ).toHaveLength(1)
  })

  it('surfaces a new gateway read failure without reporting old-mode totals', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValue({ response: { status: 503 } })
    await expect(getTraffic()).rejects.toMatchObject({
      response: { status: 503 },
    })
    expect(get).toHaveBeenCalledTimes(1)
  })
})
