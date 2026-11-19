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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { LineManager } from '../index'
import { configFixture, nativeChannels } from './fixtures'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})
it('keeps pending gateway loading visible after saving a new configuration revision', async () => {
  let revision = 7
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = []
    if (String(url).endsWith('/config')) {
      data = { revision, config: configFixture() }
    }
    if (String(url).endsWith('/channels')) data = nativeChannels
    if (String(url).endsWith('/status')) {
      data = {
        ready: true,
        revision,
        worker_running: false,
        single_instance: false,
      }
    }
    if (String(url).endsWith('/cluster')) {
      data = {
        mode: 'cluster',
        revision,
        publication_state: 'pending',
        active_gateways: 2,
        acknowledged_gateways: 1,
        nodes: [],
      }
    }
    return { data: { success: true, data } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { impacts: [], warnings: [] } },
  })
  vi.spyOn(api, 'put').mockImplementation(async () => {
    revision = 8
    return {
      data: { success: true, data: { revision, config: configFixture() } },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const router = createRouter({
    routeTree: createRootRoute({ component: LineManager }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Advanced' }))
  expect(await screen.findByText('Cluster deployment')).toBeInTheDocument()
  expect(
    screen.queryByText('Single-instance deployment')
  ).not.toBeInTheDocument()
  expect(
    screen.getByText('Background jobs run on control nodes')
  ).toBeInTheDocument()
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Preview and publish' })
  )
  await screen.findByRole('dialog', { name: 'Review configuration impact' })
  await user.type(
    screen.getByLabelText('Change reason'),
    'verify revision delivery'
  )
  await user.click(
    screen.getByRole('button', { name: 'Publish configuration' })
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    await screen.findByText('Saved configuration revision:', { exact: false })
  ).toHaveTextContent('8')
  expect(
    screen.getByText(
      'Configuration is saved. Waiting for online gateways to load it.'
    )
  ).toBeInTheDocument()
  expect(
    screen.queryByText('All online gateways have loaded the saved revision.')
  ).not.toBeInTheDocument()
})
