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
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { StorageCapacityPanel } from '../components/storage-capacity-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})

function renderCapacity() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <StorageCapacityPanel />
    </QueryClientProvider>
  )
}

it('shows missing growth as unknown instead of zero before enough history exists', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        observed_at: 1700000000,
        database_engine: 'sqlite',
        database_bytes: null,
        database_size_available: false,
        diagnostic_estimated_bytes: 1048576,
        trace_records: 4,
        attempt_records: 6,
        sample_records: 10,
        history_hours: 0,
        net_growth_bytes_per_day: null,
        projected_diagnostic_bytes_30_days: null,
      },
    },
  })
  renderCapacity()
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Growth is unknown'
  )
  expect(screen.getAllByText('Unknown')).toHaveLength(3)
  expect(
    screen.getByText(/Database allocation statistics are unavailable/)
  ).toBeInTheDocument()
})

it('allows retry after a failed capacity query and presents the recovered estimate', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('unavailable'))
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          observed_at: 1700003600,
          database_engine: 'mysql',
          database_bytes: 10485760,
          database_size_available: true,
          diagnostic_estimated_bytes: 1048576,
          trace_records: 4,
          attempt_records: 6,
          sample_records: 10,
          history_hours: 1,
          net_growth_bytes_per_day: 0,
          projected_diagnostic_bytes_30_days: 1048576,
        },
      },
    })
  renderCapacity()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('10 MiB')).toBeInTheDocument()
  expect(screen.queryByText(/Growth is unknown/)).not.toBeInTheDocument()
})
