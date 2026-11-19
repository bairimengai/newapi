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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ClusterProtocolPanel } from '../components/cluster-protocol-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})
function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ClusterProtocolPanel />
    </QueryClientProvider>
  )
}
it('does not call a saved revision fully loaded while an online gateway is pending', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: String(url).endsWith('/cluster')
        ? {
            mode: 'cluster',
            revision: 4,
            publication_state: 'pending',
            acknowledged_gateways: 1,
            active_gateways: 2,
            nodes: [
              {
                name: 'node-b',
                role: 'gateway',
                revision: 3,
                heartbeat: 1700000000000,
                last_error: '',
              },
            ],
          }
        : [
            {
              kind: 'task',
              retry_boundary: 'before_acceptance_explicit_rejection_only',
              completion:
                'submission_accepted; final_result_uses_native_task_query',
              first_text: false,
              token_threshold: false,
            },
          ],
    },
  }))
  renderPanel()
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Waiting for online gateways'
  )
  expect(
    screen.queryByText('All online gateways have loaded the saved revision.')
  ).not.toBeInTheDocument()
  expect(
    await screen.findByText(
      'Submission accepted; query final results through native tasks'
    )
  ).toBeInTheDocument()
  expect(screen.getAllByText('Not applicable')).toHaveLength(2)
})
it('shows a single gateway without claiming global ordering or waiting for other nodes', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: String(url).endsWith('/cluster')
        ? { mode: 'standalone', revision: 4 }
        : [],
    },
  }))
  renderPanel()
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Single gateway mode'
  )
  expect(
    screen.queryByText('All online gateways have loaded the saved revision.')
  ).not.toBeInTheDocument()
})
