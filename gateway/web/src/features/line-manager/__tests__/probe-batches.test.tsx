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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ProbeBatchesPanel } from '../components/probe-batches-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
})
it('submits selected health entities as an inspection batch with an idempotency key after explicit scheduling', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { items: [], total: 0 }
    if (String(url).endsWith('/states')) {
      data = [{ key: 'model:4:m', status: 'disabled' }]
    }
    if (String(url).endsWith('/batches/batch-1')) {
      data = { batch: { id: 'batch-1' }, tasks: [], actions: [] }
    }
    return { data: { success: true, data } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { batch: { id: 'batch-1' } } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ProbeBatchesPanel />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Create probe batch' }))
  const dialog = screen.getByRole('dialog', { name: 'Create probe batch' })
  const schedule = within(dialog).getByRole('button', {
    name: 'Schedule probe batch',
  })
  expect(schedule).toBeDisabled()
  await user.click(
    within(dialog).getByRole('combobox', { name: 'Probe targets' })
  )
  await user.click(await screen.findByRole('option', { name: /model:4:m/ }))
  await user.keyboard('{Escape}')
  await user.type(
    within(dialog).getByLabelText('Batch reason'),
    'Inspect configured candidate'
  )
  expect(post).not.toHaveBeenCalled()
  await user.click(schedule)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/line-manager/probes/batches', {
      keys: ['model:4:m'],
      mode: 'inspection',
      reason: 'Inspect configured candidate',
      request_id: expect.any(String),
    })
  )
})
