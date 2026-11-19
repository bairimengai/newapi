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
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ExportJobsPanel } from '../components/export-jobs-panel'

const clients: QueryClient[] = []
afterEach(() => {
  for (const client of clients) client.clear()
  clients.length = 0
})

describe('background diagnostic exports', () => {
  it('freezes applied filters at opening and reuses the request ID after a failed create', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { items: [], total: 0 } },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('connection lost'))
      .mockResolvedValue({
        data: { success: true, data: { id: 'export-one', status: 'queued' } },
      })
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    clients.push(client)
    const view = render(
      <QueryClientProvider client={client}>
        <ExportJobsPanel
          filters={{
            alias: 'a',
            channel_id: 7,
            success: false,
            error_code: undefined,
          }}
        />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    expect(api.get).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', { name: 'Background export jobs' })
    )
    view.rerender(
      <QueryClientProvider client={client}>
        <ExportJobsPanel filters={{ alias: 'different-filter' }} />
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('button', { name: 'Create export job' }))
    await waitFor(() => expect(screen.getByRole('alert')).toBeVisible())
    const initialBody: unknown = post.mock.calls[0][1]
    expect(initialBody).toEqual({
      request_id: expect.any(String),
      max_rows: 100000,
      filters: { alias: 'a', channel_id: '7', success: 'false' },
    })
    await user.click(screen.getByRole('button', { name: 'Create export job' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post.mock.calls[1]).toEqual([
      '/api/line-manager/exports',
      initialBody,
    ])
    await screen.findByText(
      'Export job queued. Processing continues after this dialog closes.'
    )
  })

  it('disables download for expired and incomplete jobs', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            {
              id: 'expired',
              status: 'completed',
              created_at: 1,
              cutoff_at: 1,
              snapshot_at: 1,
              expires_at: 2,
              total_rows: 3,
              exported_rows: 3,
            },
            {
              id: 'failed',
              status: 'failed',
              created_at: 1,
              cutoff_at: 1,
              expires_at: 9999999999,
              total_rows: 100001,
              exported_rows: 0,
              error: 'export row limit exceeded',
            },
          ],
          total: 2,
        },
      },
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    render(
      <QueryClientProvider client={client}>
        <ExportJobsPanel filters={{}} />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: 'Background export jobs' })
    )
    const downloads = await screen.findAllByRole('button', {
      name: 'Download CSV',
    })
    expect(downloads).toHaveLength(2)
    for (const download of downloads) expect(download).toBeDisabled()
    expect(screen.getByText('export row limit exceeded')).toBeVisible()
  })
})
