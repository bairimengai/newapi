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

import { ProbeBudgetsPanel } from '../components/probe-budgets-panel'

const clients: QueryClient[] = []
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
})
it('keeps unknown usage reserved until verified tokens and a reason are explicitly confirmed', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const data = String(url).endsWith('/budgets')
      ? {
          day: '2026-11-19',
          config: {
            timezone: 'Asia/Shanghai',
            daily_calls: 100,
            daily_tokens: 1000,
            target_daily_calls: 10,
            target_daily_tokens: 100,
          },
          ledgers: [
            {
              id: 'global-ledger',
              scope: 'global',
              calls: 2,
              tokens: 200,
              unknown: 1,
            },
          ],
          total: 1,
          strict_cost_supported: false,
        }
      : {
          items: [
            {
              id: 'attempt-unknown',
              task_id: 'task-1',
              channel_id: 4,
              model: 'm',
              status: 'unknown_usage',
              reserved_tokens: 200,
              accounted_tokens: 200,
            },
          ],
          total: 1,
        }
    return { data: { success: true, data } }
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { reconciled: true } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ProbeBudgetsPanel />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Reconcile usage' })
  )
  const dialog = screen.getByRole('alertdialog')
  const confirm = within(dialog).getByRole('button', {
    name: 'Confirm reconciliation',
  })
  expect(confirm).toBeDisabled()
  expect(post).not.toHaveBeenCalled()
  await user.type(within(dialog).getByLabelText('Verified total tokens'), '25')
  expect(confirm).toBeDisabled()
  await user.type(
    within(dialog).getByLabelText('Reconciliation reason'),
    'Verified provider usage receipt'
  )
  await user.click(confirm)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/line-manager/probes/reconcile', {
      id: 'attempt-unknown',
      tokens: 25,
      reason: 'Verified provider usage receipt',
    })
  )
  expect(await screen.findByText('800')).toBeInTheDocument()
})
