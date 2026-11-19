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
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { NotificationsPanel } from '../components/notifications-panel'
import type { Notification } from '../notifications-api'

const clients: QueryClient[] = []
const notification: Notification = {
  id: 12,
  case_id: 'case-one',
  group_id: 'ops',
  event_count: 8,
  status: 'failed',
  created_at: 1700000000,
  due_at: 1700000000,
  tries: 3,
  last_error: 'SMTP timeout',
  resend_of: 0,
  actor_id: 1,
  note: '',
}
function renderNotifications(
  item = notification,
  health: {
    worker_scope?: string
    worker_state?: string
    worker_running?: boolean
    worker_lease_expires_at?: number
    counter_scope?: string
  } = {}
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (String(url).endsWith('/status')) {
      return {
        data: {
          success: true,
          data: {
            enabled: true,
            pending: 2,
            sending: 0,
            failed: 1,
            oldest_pending_seconds: 10,
            unbatched_events: 0,
            unknown_last_hour: 1,
            worker_running: true,
            worker_scope: 'process',
            worker_state: 'running',
            counter_scope: 'database',
            ...health,
          },
        },
      }
    }
    if (String(url).endsWith('/notifications/12')) {
      return {
        data: {
          success: true,
          data: {
            notification: item,
            events: [
              {
                id: 7,
                created_at: 1700000000,
                kind: 'disabled',
                detail: 'Channel 1 failed; configured backup 2 selected',
                request_id: 'request-one',
              },
            ],
            deliveries: [
              {
                id: 8,
                notification_id: 12,
                try_number: 1,
                started_at: 1700000000,
                finished_at: 1700000001,
                status: 'unknown',
                error: 'SMTP acceptance could not be confirmed',
              },
            ],
          },
        },
      }
    }
    return { data: { success: true, data: { items: [item], total: 1 } } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <NotificationsPanel caseID='' onCaseChange={vi.fn()} />
    </QueryClientProvider>
  )
  return { get, user: userEvent.setup() }
}
afterEach(() => {
  for (const client of clients) client.clear()
  clients.length = 0
})

describe('notification evidence and resend', () => {
  it('identifies the cluster mail lease and shared database counters', async () => {
    renderNotifications(notification, {
      worker_running: true,
      worker_scope: 'cluster_controller_lease',
      worker_state: 'running',
      worker_lease_expires_at: 1700000000000,
      counter_scope: 'cluster_database',
    })
    expect(
      await screen.findByText('Mail controller lease active')
    ).toBeVisible()
    expect(screen.getByText(/Controller lease expires at:/)).toHaveTextContent(
      '2023-11-'
    )
    expect(
      screen.getByText(
        'Notification counts include all nodes sharing this database.'
      )
    ).toBeVisible()
    expect(screen.queryByText('Mail worker running')).not.toBeInTheDocument()
  })

  it.each([
    ['stopped', 'No active mail controller lease'],
    ['unavailable', 'Mail worker status unavailable'],
  ])(
    'does not show a running mail controller when lease state is %s',
    async (state, label) => {
      renderNotifications(notification, {
        worker_running: false,
        worker_scope: 'cluster_controller_lease',
        worker_state: state,
        counter_scope: 'cluster_database',
      })
      expect(await screen.findByText(label)).toBeVisible()
      expect(
        screen.queryByText('Mail controller lease active')
      ).not.toBeInTheDocument()
      expect(
        screen.queryByText(/Controller lease expires at:/)
      ).not.toBeInTheDocument()
    }
  )

  it('hides a previously active worker when the refreshed status is unavailable', async () => {
    const { get, user } = renderNotifications()
    expect(await screen.findByText('Mail worker running')).toBeVisible()
    get.mockRejectedValue(new Error('status storage unavailable'))
    await user.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() =>
      expect(screen.queryByText('Mail worker running')).not.toBeInTheDocument()
    )
  })

  it('shows unknown delivery attempts with associated incident evidence without claiming delivery', async () => {
    const { user } = renderNotifications()
    await user.click(
      await screen.findByRole('button', { name: 'Delivery details' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Delivery details',
    })
    await waitFor(() =>
      expect(
        within(dialog).getByText('SMTP acceptance could not be confirmed')
      ).toBeVisible()
    )
    expect(within(dialog).getByText('unknown')).toBeVisible()
    expect(
      within(dialog).getByText('Channel 1 failed; configured backup 2 selected')
    ).toBeVisible()
    expect(within(dialog).getByText('request-one')).toBeVisible()
  })

  it('blocks resend while the notification is already pending', async () => {
    renderNotifications({ ...notification, status: 'pending' })
    expect(
      await screen.findByRole('button', { name: 'Resend notification' })
    ).toBeDisabled()
  })

  it('requires a reason and keeps the same idempotency identifier after a failed resend', async () => {
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('response lost'))
      .mockResolvedValue({
        data: {
          success: true,
          data: { ...notification, id: 13, status: 'pending', resend_of: 12 },
        },
      })
    const { user } = renderNotifications()
    await user.click(
      await screen.findByRole('button', { name: 'Resend notification' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Confirm notification resend',
    })
    expect(
      within(dialog).getByRole('button', { name: 'Queue resend' })
    ).toBeDisabled()
    await user.type(
      within(dialog).getByLabelText('Resend reason'),
      'SMTP repaired'
    )
    await user.click(
      within(dialog).getByRole('button', { name: 'Queue resend' })
    )
    await waitFor(() => expect(within(dialog).getByRole('alert')).toBeVisible())
    const initialBody: unknown = post.mock.calls[0][1]
    expect(initialBody).toEqual({
      note: 'SMTP repaired',
      request_id: expect.any(String),
    })
    await user.click(
      within(dialog).getByRole('button', { name: 'Queue resend' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post.mock.calls[1]).toEqual([
      '/api/line-manager/notifications/12/resend',
      initialBody,
    ])
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Confirm notification resend' })
      ).not.toBeInTheDocument()
    )
  })

  it('sends the selected status to the server instead of filtering only the visible page', async () => {
    const { user, get } = renderNotifications()
    await user.selectOptions(
      screen.getByLabelText('Notification status'),
      'smtp_accepted'
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/line-manager/notifications',
        expect.objectContaining({
          params: expect.objectContaining({ status: 'smtp_accepted', page: 1 }),
        })
      )
    )
    expect(
      screen.getByRole('option', {
        name: 'SMTP accepted (delivery unconfirmed)',
      })
    ).toBeInTheDocument()
  })
})
