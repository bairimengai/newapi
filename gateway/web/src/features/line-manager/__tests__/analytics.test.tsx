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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { AnalyticsPanel } from '../components/analytics-panel'
import { ChannelAnomalyChart } from '../components/channel-anomaly-chart'

it('shows delivered quality failures within successful attempts when reported by the gateway', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        channels: [
          {
            channel_id: 6,
            attempts: 7,
            successful_attempts: 5,
            failed_attempts: 2,
            delivered_quality_failures: 3,
          },
          {
            channel_id: 7,
            attempts: 4,
            successful_attempts: 4,
            failed_attempts: 0,
          },
          {
            channel_id: 8,
            attempts: 2,
            successful_attempts: 2,
            failed_attempts: 0,
            delivered_quality_failures: 0,
          },
        ],
        coverage: { attempts_complete: true },
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ChannelAnomalyChart channels={[]} />
    </QueryClientProvider>
  )
  expect(
    await screen.findByText('Success 5 (3 failed quality checks)')
  ).toBeVisible()
  expect(screen.getByText('Failure 2')).toBeVisible()
  expect(screen.getByText('Success 4')).toBeVisible()
  expect(screen.getByText('Success 2')).toBeVisible()
  client.clear()
})

it('keeps native billing coverage explicit and drills into channels using the applied request filters', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        requests: 2,
        attempts: 3,
        first_assignments: 2,
        start_time: 1,
        end_time: 2,
        request_statuses: [],
        coverage: {
          attempts_complete: true,
          expired_details: 0,
          unindexed_requests: 0,
          unknown_usage_attempts: 1,
        },
        latencies: {},
        retried_requests: 1,
        rescued_requests: 1,
        error_distribution: [
          { status: 503, error_code: 'upstream_unavailable', count: 1 },
        ],
        retry_distribution: [{ attempts: 2, count: 1 }],
        switch_reasons: [{ status: 'failure_retry', count: 1 }],
        costs: {
          status: 'partial',
          total_quota: '15',
          linked_requests: '1',
          unlinked_requests: '1',
        },
        channels: [
          {
            channel_id: 4,
            first_assignments: 2,
            first_assignment_share: 1,
            attempts: 3,
            attempt_share: 1,
            successful_attempts: 2,
            failed_attempts: 1,
            unknown_usage_attempts: 1,
            upstream_input_tokens: 10,
            upstream_output_tokens: 5,
            native_quota: 15,
            native_quota_share: 1,
          },
        ],
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const onChannel = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <AnalyticsPanel
        filters={{ line_id: 'daily', start_time: 1, end_time: 2 }}
        onChannel={onChannel}
      />
    </QueryClientProvider>
  )
  expect(await screen.findByText('upstream_unavailable')).toBeInTheDocument()
  expect(
    screen.getByText(
      /These are recorded native consumption units, not supplier costs/
    )
  ).toBeInTheDocument()
  expect(screen.getByText(/Linked \/ unlinked requests/)).toHaveTextContent(
    '1 / 1'
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: '#4' }))
  expect(onChannel).toHaveBeenCalledWith(4)
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/line-manager/analytics',
      expect.objectContaining({
        params: expect.objectContaining({
          line_id: 'daily',
          start_time: 1,
          end_time: 2,
        }),
      })
    )
  )
  client.clear()
})
