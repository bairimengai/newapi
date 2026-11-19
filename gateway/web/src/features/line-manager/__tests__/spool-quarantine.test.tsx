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
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SpoolQuarantinePanel } from '../components/spool-quarantine-panel'

it('keeps original evidence visible when a controlled retry rejects a malformed record', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 'record-1',
            kind: 'trace',
            created_at: 1700000000,
            size: 10,
            reason: 'Malformed evidence',
            retries: 0,
          },
        ],
        total: 1,
      },
    },
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Original evidence is malformed' },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <SpoolQuarantinePanel />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Retry original record' })
  )
  const dialog = screen.getByRole('alertdialog')
  expect(
    within(dialog).getByRole('button', { name: 'Continue' })
  ).toBeDisabled()
  await user.type(
    within(dialog).getByLabelText('Retry reason'),
    'Storage repaired; validate original'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/line-manager/diagnostics/spool/quarantine/record-1/retry',
      { note: 'Storage repaired; validate original' }
    )
  )
  expect(
    await within(dialog).findByText('Original evidence is malformed')
  ).toBeInTheDocument()
  expect(screen.getAllByText('record-1').length).toBeGreaterThan(0)
  client.clear()
})
