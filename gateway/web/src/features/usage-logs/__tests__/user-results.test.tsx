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
import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { UsageLogsProvider } from '../components/usage-logs-provider'
import { UserResultsTable } from '../components/user-results-table'
import { usageLogSchema } from '../data/schema'

it('counts a recovered request once and separates terminal outcomes within the requested user scope', async () => {
  const rows = [
    {
      id: 'recovered',
      status: 'success',
      user_id: 7,
      token_id: 12,
      created_at: 1700000000,
      attempts_count: 3,
      failures_count: 2,
    },
    {
      id: 'all-failed',
      status: 'failed',
      user_id: 7,
      token_id: 12,
      created_at: 1700000000,
      attempts_count: 3,
      failures_count: 3,
    },
    { id: 'pending', status: 'running' },
  ]
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url.startsWith('/api/log/self?')) {
      const id = new URL(url, 'http://localhost').searchParams.get('request_id')
      const base = usageLogSchema.parse({
        id: 1,
        user_id: 7,
        token_id: 12,
        request_id: 'recovered',
        created_at: 1700000000,
        type: 2,
        content: '',
        model_name: 'delivered-model',
        prompt_tokens: 128,
        completion_tokens: 64,
      })
      const items =
        id === 'recovered'
          ? [
              { ...base, type: 5, model_name: 'earlier-error' },
              { ...base, user_id: 9, model_name: 'other-user' },
              base,
            ]
          : []
      return { data: { success: true, data: { items, total: items.length } } }
    }
    const params = config?.params as { status: string }
    const items = rows.filter((row) => row.status === params.status)
    return { data: { success: true, data: { items, total: items.length } } }
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <UserResultsTable userId={7} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  expect(
    await screen.findByRole('button', { name: 'Request succeeded 1' })
  ).toBeTruthy()
  expect(
    await within(screen.getByRole('table')).findByText('delivered-model')
  ).toBeTruthy()
  expect(screen.getByText('128 / 64')).toBeTruthy()
  expect(screen.queryByText('earlier-error')).toBeNull()
  expect(screen.queryByText('other-user')).toBeNull()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Request failed 1' })
  )
  expect(await screen.findByText('all-failed')).toBeTruthy()
  expect(screen.queryByText('recovered')).toBeNull()
  expect(screen.queryByText('pending')).toBeNull()
  expect(
    get.mock.calls
      .filter(([url]) => url.endsWith('/traces'))
      .every(
        ([, config]) =>
          (config?.params as { user_id?: number } | undefined)?.user_id === 7
      )
  ).toBe(true)
})
it('narrows a truncated log window and leaves an unconfirmed retry error unlinked', async () => {
  const { loadUserResultLogs } = await import('../lib/user-result-logs')
  const trace = {
    id: 'missing-final',
    user_id: 7,
    token_id: 12,
    status: 'failed',
    created_at: 1000,
    complete_ms: 2000,
    attempts_count: 2,
  } as import('@/features/line-manager/types').Trace
  const second = { ...trace, id: 'confirmed' }
  const log = usageLogSchema.parse({
    id: 23,
    user_id: 7,
    token_id: 12,
    request_id: trace.id,
    type: 5,
    created_at: 1001,
    content: 'first attempt',
    other: JSON.stringify({ admin_info: { use_channel: ['1'] } }),
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const params = new URL(url, 'http://localhost').searchParams
    const id = params.get('request_id')
    const items =
      id === second.id
        ? [
            {
              ...log,
              request_id: second.id,
              content: 'final error',
              other: JSON.stringify({
                admin_info: { use_channel: ['1', '2'] },
              }),
            },
          ]
        : [log]
    return { data: { success: true, data: { items, total: id ? 1 : 150 } } }
  })
  const linked = await loadUserResultLogs(
    [trace, second],
    false,
    new AbortController().signal
  )
  expect(linked[trace.id]).toBeUndefined()
  expect(linked[second.id]?.content).toBe('final error')
  expect(
    get.mock.calls.filter(([url]) => url.startsWith('/api/log?'))
  ).toHaveLength(3)
})
