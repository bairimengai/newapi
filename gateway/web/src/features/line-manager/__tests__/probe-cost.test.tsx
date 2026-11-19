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
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  ProbeCostEditor,
  type ProbeCostSettings,
} from '../components/probe-cost-editor'
import { ProbeCostPanel } from '../components/probe-cost-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})
function mount(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return render(
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
}

it('binds a supplier contract to the selected channel while keeping configuration changes in the draft', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { channel_fingerprint: 'f'.repeat(64) } },
  })
  const post = vi.spyOn(api, 'post')
  const put = vi.spyOn(api, 'put')
  function Draft() {
    const [value, setValue] = useState<ProbeCostSettings>({
      cost_currency: 'USD',
      cost_contracts: [
        {
          channel_id: 4,
          model: 'actual',
          channel_fingerprint: '',
          max_cost_micros: 10000,
          reference: 'supplier contract',
          valid_until: 2000000000,
        },
      ],
    })
    return (
      <ProbeCostEditor
        value={value}
        onChange={(patch) => setValue((before) => ({ ...before, ...patch }))}
      />
    )
  }
  mount(<Draft />)
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Actual model'), '-suffix')
  expect(screen.getByLabelText('Actual model')).toHaveValue('actual-suffix')
  expect(screen.getByLabelText('Actual model')).toHaveFocus()
  await user.click(
    screen.getByRole('button', { name: 'Bind current channel configuration' })
  )
  expect(
    await screen.findByText('Bound to the current channel configuration')
  ).toBeInTheDocument()
  expect(get).toHaveBeenCalledWith(
    '/api/line-manager/probes/costs/channels/4',
    expect.anything()
  )
  expect(post).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Remove contract' }))
  expect(screen.getByRole('alertdialog')).toBeInTheDocument()
  await user.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Cancel',
    })
  )
  expect(screen.getByLabelText('Actual model')).toHaveValue('actual-suffix')
})

it('requires independent bill evidence and accepts an overcharge without silently capping its amount', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 'a1',
            channel_id: 4,
            model: 'actual',
            status: 'completed',
            cost_currency: 'USD',
            accounted_cost_micros: 100,
            reserved_cost_micros: 100,
          },
        ],
        total: 1,
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { reconciled: true } } })
  mount(<ProbeCostPanel />)
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Verify supplier bill' })
  )
  const dialog = screen.getByRole('alertdialog')
  const confirm = within(dialog).getByRole('button', { name: 'Confirm' })
  expect(confirm).toBeDisabled()
  await user.type(
    within(dialog).getByLabelText(/Verified supplier cost \(millionths\)/),
    '150'
  )
  expect(confirm).toBeDisabled()
  await user.type(
    within(dialog).getByLabelText('Supplier bill or review evidence'),
    'Invoice with verified overcharge'
  )
  await user.click(confirm)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/probes/costs/reconcile',
      {
        id: 'a1',
        cost_micros: 150,
        currency: 'USD',
        reason: 'Invoice with verified overcharge',
      }
    )
  )
})

it('keeps the bill dialog and supplied evidence when reconciliation fails', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 'a1',
            channel_id: 4,
            model: 'actual',
            status: 'completed',
            cost_currency: 'USD',
            accounted_cost_micros: 100,
            reserved_cost_micros: 100,
          },
        ],
        total: 1,
      },
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: false,
      message: 'Reservation changed; reload before review',
    },
  })
  mount(<ProbeCostPanel />)
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Verify supplier bill' })
  )
  const dialog = screen.getByRole('alertdialog')
  await user.type(
    within(dialog).getByLabelText(/Verified supplier cost \(millionths\)/),
    '0'
  )
  await user.type(
    within(dialog).getByLabelText('Supplier bill or review evidence'),
    'Verified no charge'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Confirm' }))
  expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
  expect(
    within(dialog).getByLabelText('Supplier bill or review evidence')
  ).toHaveValue('Verified no charge')
})
