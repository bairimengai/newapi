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
import { render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { OperationsPanel } from '../components/operations-panel'
import { getProbeTasks } from '../probes-api'
import { configFixture } from './fixtures'

it('preserves server pagination metadata for probe tasks rather than treating one page as the total', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [{ id: 'task-on-page-two' }],
      meta: { total: 41, page: 2, page_size: 20 },
    },
  })
  expect(await getProbeTasks({ page: 2, page_size: 20 })).toEqual({
    items: [{ id: 'task-on-page-two' }],
    total: 41,
  })
})

it('exposes budget inspection and batch creation without triggering probes on page load', async () => {
  const post = vi.spyOn(api, 'post')
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = {
      items: [],
      ledgers: [],
      total: 0,
      config: {},
      policy: { sources: {}, health: {}, quality: {}, recovery: {} },
    }
    if (String(url).endsWith('/diagnostics')) {
      data = { pending_backfill: 0, spool: {}, runs: [] }
    }
    if (String(url).endsWith('/probes/tasks')) data = []
    return { data: { success: true, data } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <OperationsPanel config={configFixture()} />
    </QueryClientProvider>
  )
  expect(
    await screen.findByRole('heading', { name: 'Probe budgets' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Create probe batch' })
  ).toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  client.clear()
})
