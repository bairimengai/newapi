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
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConversationLog } from '../components/conversation-log'

it('looks up only the submitted request and clears the previous conversation when the ID changes', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        enabled: true,
        attempts: [
          {
            id: 'attempt-1',
            channel: 4,
            model: 'test-model',
            status: 200,
            request: { text: 'sent-to-model', partial: false },
            response: { text: 'upstream-answer', partial: true },
          },
        ],
      },
    },
  })
  const del = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  try {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ConversationLog />
      </QueryClientProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: 'Conversation log' }))
    const input = await screen.findByRole('textbox', { name: 'Request ID' })
    fireEvent.change(input, { target: { value: 'request-1' } })
    expect(get).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByText('upstream-answer')).toBeTruthy()
    expect(screen.getByText('sent-to-model')).toBeTruthy()
    expect(screen.getByText(/Incomplete/)).toBeTruthy()
    expect(get).toHaveBeenCalledWith(
      '/api/log/conversation',
      expect.objectContaining({ params: { request_id: 'request-1' } })
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Delete conversation log' })
    )
    expect(del).not.toHaveBeenCalled()
    fireEvent.click(
      await screen.findByRole('button', { name: 'Delete' })
    )
    expect(
      await screen.findByText('No retained conversation for this request')
    ).toBeTruthy()
    expect(del).toHaveBeenCalledWith('/api/log/conversation', {
      params: { request_id: 'request-1' },
    })
    fireEvent.change(input, { target: { value: 'request-2' } })
    expect(screen.queryByText('upstream-answer')).toBeNull()
  } finally {
    get.mockRestore()
    del.mockRestore()
  }
})
