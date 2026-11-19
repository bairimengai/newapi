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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { NativeTaskResults } from '../components/native-task-results'
import { TracePanel } from '../components/trace-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})
it('shows task acceptance separately from completion and retrieves authoritative native task results', async () => {
  const trace = {
    id: 'request-task',
    created_at: 1700000000,
    user_id: 1,
    token_id: 2,
    alias: 'video',
    line_id: 'daily',
    revision: 3,
    success: true,
    status: 'success',
    attempts_count: 1,
    failures_count: 0,
    first_packet_ms: 1,
    first_text_ms: null,
    complete_ms: 12,
    input_tokens: 0,
    output_tokens: 0,
    usage_source: 'unknown',
    response_written: true,
    error: '',
    protocol: 'task',
    result_state: 'accepted',
    attempts: [
      {
        number: 1,
        channel_id: 1,
        model: 'video-model',
        line_id: 'daily',
        success: true,
        status: 200,
        error: '',
        error_code: '',
        elapsed_ms: 12,
        first_packet_ms: 1,
        first_text_ms: null,
        input_tokens: 0,
        output_tokens: 0,
        usage_source: 'unknown',
        response_written: true,
        quality: 'unknown',
        protocol: 'task',
        result_state: 'accepted',
        task_id: 'native-task',
        upstream_task_id: 'provider-task',
        session_established: false,
      },
    ],
  }
  let completed = false
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { items: [], total: 0 }
    if (String(url).endsWith('/traces')) data = { items: [trace], total: 1 }
    if (String(url).endsWith('/traces/request-task')) data = trace
    if (String(url).endsWith('/logs/request-task/tasks')) {
      data = {
        items: [
          {
            attempt: 1,
            task_id: 'native-task',
            submission_state: 'accepted',
            available: true,
            status: completed ? 'SUCCESS' : 'IN_PROGRESS',
            progress: completed ? '100%' : '40%',
            terminal: completed,
          },
        ],
        source: 'native_task_database',
        submission_is_not_completion: true,
      }
    }
    return { data: { success: true, data } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <TracePanel />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'request-task' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Request attempt details',
  })
  expect(
    await within(dialog).findByText(
      'Task accepted; generation is not complete.'
    )
  ).toBeInTheDocument()
  expect(
    within(dialog).getByText('Task accepted; generation is not complete.')
  ).toHaveClass('whitespace-normal', 'max-w-full')
  expect(within(dialog).queryByText('Success')).not.toBeInTheDocument()
  expect(within(dialog).getByText('provider-task')).toBeInTheDocument()
  await user.click(
    within(dialog).getByRole('button', { name: 'Query native task results' })
  )
  expect(await within(dialog).findByText('40%')).toBeInTheDocument()
  expect(within(dialog).getByText('In progress')).toBeInTheDocument()
  expect(
    within(dialog).queryByText('Generation completed')
  ).not.toBeInTheDocument()
  completed = true
  await user.click(
    within(dialog).getByRole('button', { name: 'Refresh task results' })
  )
  expect(
    await within(dialog).findByText('Generation completed')
  ).toBeInTheDocument()
})

it('allows retry after native task lookup fails and keeps a missing task outcome unknown', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('temporary unavailable'))
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [{ attempt: 1, task_id: 'missing-task', available: false }],
        },
      },
    })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <NativeTaskResults id='request-task' />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Query native task results' })
  )
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('Task record unavailable; completion is unknown')
  ).toBeInTheDocument()
  expect(screen.queryByText('Generation completed')).not.toBeInTheDocument()
})
