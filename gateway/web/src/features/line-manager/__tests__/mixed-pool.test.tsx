import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConfigEditor } from '../components/config-editor'
import { MixedPoolEditor } from '../components/mixed-pool-editor'
import {
  mixedLayout,
  mixedEntries,
  moveMixedEntry,
  reconcileMixedPool,
  swapMixTargets,
} from '../mixed-pool'
import { configSchema, type Pool } from '../types'
import { configFixture, nativeChannels } from './fixtures'

it('creates an equal-share group, separates backup and independent roles, and preserves the previous scheduling mode on dissolve', async () => {
  const config = configFixture()
  const initial = config.routing.lines[0].pools[0]
  initial.channels[0].models.push({ name: 'spare', enabled: true })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        groups: [{ id: 'Mix group 1', inflight: 10, queued: 2 }],
        models: [
          {
            channel_id: 1,
            model: 'model-one',
            inflight: 6,
            effective_limit: 8,
          },
        ],
      },
    },
  })
  let latest = initial
  function Harness() {
    const [pool, setPool] = useState(initial)
    return (
      <MixedPoolEditor
        pool={pool}
        lineID='daily'
        channels={nativeChannels}
        blocked={() => false}
        onChange={(v) => {
          latest = v
          setPool(v)
        }}
      />
    )
  }
  const view = render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Create mix group' }))
  for (const n of ['model-one', 'model-two']) {
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(n) }))
  }
  fireEvent.click(screen.getByRole('button', { name: 'Apply to draft' }))
  expect(latest.mix_groups?.[0].members.map((m) => m.weight)).toEqual([1, 1])
  const group = screen.getByText('Mix group 1').closest('details')
  if (!group) throw new Error('Missing group')
  expect(group.open).toBe(true)
  await waitFor(() =>
    expect(group.querySelector('summary')?.textContent).toContain('Queued 2')
  )
  expect(within(group).queryByRole('combobox')).toBeNull()
  const toggle = within(group).getByRole('switch', { name: /model-one$/ })
  fireEvent.click(toggle)
  expect(latest.channels[0].models[0].enabled).toBe(false)
  fireEvent.click(toggle)
  expect(latest.channels[0].models[0].enabled).toBe(true)
  fireEvent.click(
    within(group).getByRole('button', { name: /Swap positions .*model-two$/ })
  )
  const dialog = await screen.findByRole('dialog')
  fireEvent.click(within(dialog).getByRole('button', { name: /spare$/ }))
  expect(latest.mix_groups?.[0].members.map((m) => m.model)).toEqual([
    'model-one',
    'spare',
  ])
  fireEvent.click(
    within(group).getByRole('button', { name: /Swap positions .*spare$/ })
  )
  fireEvent.click(
    within(await screen.findByRole('dialog')).getByRole('button', {
      name: /model-two$/,
    })
  )

  fireEvent.click(within(group).getByRole('button', { name: 'Group settings' }))
  fireEvent.click(within(group).getByRole('button', { name: 'Move to bottom' }))
  expect(latest.mix_groups?.[0].after_singles).toBe(1)
  expect(group.querySelector('summary')?.textContent).toContain('Position 2')
  const scheduling = screen.getByRole('combobox', { name: 'Entry scheduling' })
  expect(scheduling).toHaveValue('ordered')
  fireEvent.change(scheduling, { target: { value: 'weighted' } })
  expect(latest.mix_ordered).toBe(false)
  expect(group.querySelector('summary')?.textContent).toContain('Entry share')
  fireEvent.change(screen.getByRole('combobox', { name: 'Entry scheduling' }), {
    target: { value: 'ordered' },
  })
  expect(latest.mix_ordered).toBe(true)
  expect(group.querySelector('summary')?.textContent).not.toContain(
    'Entry share'
  )
  fireEvent.change(
    within(group).getByRole('combobox', { name: 'Move to position' }),
    {
      target: { value: '0' },
    }
  )
  expect(latest.mix_groups?.[0].after_singles).toBe(0)
  expect(within(group).getAllByText(/6 \/ 8/).length).toBeGreaterThan(0)
  fireEvent.change(
    within(group).getByRole('combobox', { name: 'Designated backup' }),
    {
      target: { value: JSON.stringify([1, 'spare']) },
    }
  )
  expect(mixedLayout(latest).total).toBe(1)
  fireEvent.click(screen.getByRole('button', { name: /Settings .*spare/ }))
  fireEvent.click(
    screen.getByRole('checkbox', {
      name: 'Also receive independent traffic',
    })
  )
  expect(mixedLayout(latest).total).toBe(2)
  config.routing.lines[0].pools[0] = latest
  expect(
    configSchema.parse(config).routing.lines[0].pools[0].mix_groups
  ).toEqual(latest.mix_groups)
  fireEvent.click(within(group).getByRole('button', { name: 'Group settings' }))
  fireEvent.click(within(group).getByRole('button', { name: 'Dissolve group' }))
  expect(latest.mix_groups).toBeUndefined()
  expect(latest.mix_singles).toBeUndefined()
  expect(latest.mode).toEqual(initial.mode)
  view.unmount()
  client.clear()
})
it('keeps weights on channel replacement and removes references to deleted candidates', () => {
  const original = configFixture().routing.lines[0].pools[0]
  const ch = { ...original.channels[0], id: 2 }
  const pool: Pool = {
    ...original,
    channels: [ch],
    mix_groups: [
      {
        id: 'group',
        weight: 3,
        members: [
          {
            channel_id: 1,
            model: 'model-one',
            weight: 2,
            backup: { channel_id: 1, model: 'model-two' },
          },
        ],
      },
    ],
  }
  const remapped = reconcileMixedPool(pool, { from: 1, to: 2 })
  expect(remapped.mix_groups?.[0].members[0]).toEqual({
    channel_id: 2,
    model: 'model-one',
    weight: 2,
    backup: { channel_id: 2, model: 'model-two' },
  })
  ch.models = ch.models.slice(0, 1)
  expect(
    reconcileMixedPool(remapped).mix_groups?.[0].members[0].backup
  ).toBeUndefined()
  ch.models = []
  expect(reconcileMixedPool(remapped).mix_groups).toBeUndefined()
})

it('publishes one equal-share group on the quick desk in one save at the visible revision', async () => {
  const config = configFixture()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/states') ? [] : { groups: [], models: [] },
    },
  }))
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => ({
    data: {
      success: true,
      data: {
        config: (body as { config: typeof config }).config,
        revision: 8,
      },
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <ConfigEditor
        compact
        snapshot={{ config, revision: 7 }}
        channels={nativeChannels}
        onSaved={vi.fn()}
      />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Create mix group' }))
  for (const n of ['model-one', 'model-two']) {
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(n) }))
  }
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/line-manager/config',
      expect.objectContaining({
        expected_revision: 7,
        quick_enable: true,
        config: expect.objectContaining({
          routing: expect.objectContaining({
            lines: [
              expect.objectContaining({
                pools: [
                  expect.objectContaining({
                    mix_groups: [
                      expect.objectContaining({
                        members: [
                          { channel_id: 1, model: 'model-one', weight: 1 },
                          { channel_id: 1, model: 'model-two', weight: 1 },
                        ],
                      }),
                    ],
                  }),
                ],
              }),
            ],
          }),
        }),
      })
    )
  )
  view.unmount()
  client.clear()
})

it('exchanges weighted positions and standby references while keeping physical model settings', () => {
  const base = configFixture().routing.lines[0].pools[0]
  const ref = (model: string) => ({ channel_id: 1, model })
  const pool = {
    ...base,
    channels: [
      {
        ...base.channels[0],
        models: ['A', 'B', 'C', 'D', 'E'].map((name) => ({
          name,
          enabled: name !== 'A',
          max_inflight: 2,
        })),
      },
    ],
    mix_groups: [
      {
        id: 'G',
        weight: 4,
        members: [
          { ...ref('A'), weight: 3, backup: ref('C') },
          { ...ref('B'), weight: 1 },
        ],
      },
    ],
    mix_singles: [{ ...ref('D'), weight: 2 }],
  }
  const swapped = swapMixTargets(pool, ref('A'), ref('D'))
  expect(swapped.channels).toBe(pool.channels)
  expect(swapped.mix_groups?.[0].members[0]).toEqual({
    ...ref('D'),
    weight: 3,
    backup: ref('C'),
  })
  expect(swapped.mix_singles).toEqual([{ ...ref('A'), weight: 2 }])
  const withStandby = swapMixTargets(swapped, ref('C'), ref('D'))
  expect(withStandby.mix_groups?.[0].members[0]).toEqual({
    ...ref('C'),
    weight: 3,
    backup: ref('D'),
  })
  const independents = swapMixTargets(swapped, ref('A'), ref('E'))
  expect(independents.mix_singles).toEqual([
    { ...ref('E'), weight: 2 },
    { ...ref('A'), weight: 1 },
  ])
  expect(mixedLayout(independents).total).toBe(mixedLayout(pool).total)
})

it('drags an independent model across a group without changing its weight or standby assignments', () => {
  const base = configFixture().routing.lines[0].pools[0]
  const ref = (model: string) => ({ channel_id: 1, model })
  const pool: Pool = {
    ...base,
    channels: [
      {
        ...base.channels[0],
        models: ['A', 'B', 'C', 'D'].map((name) => ({ name, enabled: true })),
      },
    ],
    mix_groups: [
      {
        id: 'G',
        weight: 1,
        members: [{ ...ref('A'), weight: 1, backup: ref('C') }],
      },
    ],
    mix_singles: [{ ...ref('B'), weight: 3 }],
  }
  const updated = moveMixedEntry(pool, mixedEntries(mixedLayout(pool)), 2, 0)
  const entries = mixedEntries(mixedLayout(updated))
  expect(
    entries.map((e) => ('group' in e ? e.group.id : e.single.model))
  ).toEqual(['D', 'G', 'B'])
  expect(updated.mix_groups?.[0].after_singles).toBe(1)
  expect(updated.mix_groups?.[0].members).toEqual(pool.mix_groups?.[0].members)
  expect(updated.mix_singles).toEqual(pool.mix_singles)
  const swapped = swapMixTargets(updated, ref('B'), ref('D'))
  expect(
    mixedEntries(mixedLayout(swapped)).map((e) =>
      'group' in e ? e.group.id : e.single.model
    )
  ).toEqual(['B', 'G', 'D'])
})
