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
import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  useChannelModelDiscovery,
  type ChannelModelDiscoveryRequest,
} from '../use-channel-model-discovery'

const request: ChannelModelDiscoveryRequest = {
  kind: 'preview',
  data: { type: 1, base_url: 'https://example.test', key: 'fixture' },
}

describe('model discovery diagnostics', () => {
  it('uses explicit upstream diagnostic evidence without conflating it with administrator authentication', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: false,
        message: 'access refused',
        diagnostic: {
          category: 'authentication',
          source: 'upstream',
          status: 403,
        },
      },
    })
    const { result } = renderHook(() =>
      useChannelModelDiscovery({ enabled: true, request })
    )
    await act(async () => result.current.fetch())
    expect(result.current.diagnostic).toMatchObject({
      source: 'upstream',
      title: 'Upstream authentication rejected',
    })
    expect(result.current.diagnostic?.help).toContain(
      'does not prove the key is invalid'
    )
  })
  it('keeps a gateway 401 distinct from proof that an upstream key is invalid', async () => {
    vi.spyOn(api, 'post').mockRejectedValue({
      response: { status: 401, data: { message: 'Unauthorized' } },
    })
    const { result } = renderHook(() =>
      useChannelModelDiscovery({ enabled: true, request })
    )
    await act(async () => result.current.fetch())
    expect(result.current).toMatchObject({
      diagnostic: { category: 'authentication', source: 'unconfirmed' },
    })
  })
  it('classifies explicit connection errors without exposing request credentials', async () => {
    vi.spyOn(api, 'post').mockRejectedValue({
      code: 'ECONNREFUSED',
      message: 'connection refused',
      config: { headers: { Authorization: 'secret' } },
    })
    const { result } = renderHook(() =>
      useChannelModelDiscovery({ enabled: true, request })
    )
    await act(async () => result.current.fetch())
    expect(result.current).toMatchObject({
      diagnostic: { category: 'connection' },
    })
  })
})
