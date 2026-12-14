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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConfigEditor } from '../components/config-editor'
import {
  applyLineStrategy,
  copyLine,
  patchCandidates,
  restoreRouting,
} from '../quick-config'
import { configSchema } from '../types'
import { configFixture, nativeChannels } from './fixtures'

const clients: QueryClient[] = []
async function renderEditor(
  config = configFixture(),
  quickReplace = false,
  compact = false
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <ConfigEditor
          snapshot={{ revision: 7, config }}
          quickReplace={quickReplace}
          compact={compact}
          channels={
            quickReplace || compact
              ? [
                  ...nativeChannels,
                  { ...nativeChannels[0], id: 2, name: 'Backup' },
                ]
              : nativeChannels
          }
          onSaved={vi.fn()}
        />
      ),
    }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return userEvent.setup()
}
afterEach(() => {
  for (const client of clients) client.clear()
  clients.length = 0
})

describe('routing quick operations', () => {
  it('creates and selects a line with ordered models across channels, then switches back', async () => {
    const config = configFixture()
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const put = vi.spyOn(api, 'put').mockImplementation(async (_, body) => ({
      data: {
        success: true,
        data: {
          config: (body as { config: typeof config }).config,
          revision: 8,
        },
      },
    }))
    const user = await renderEditor(config, false, true)
    await user.click(
      await screen.findByRole('button', { name: 'Quick create' })
    )
    const dialog = within(await screen.findByRole('dialog'))
    const name = dialog.getByLabelText('Line name')
    await user.type(name, 'daily')
    expect(dialog.getByRole('button', { name: 'Add to draft' })).toBeDisabled()
    await user.clear(name)
    await user.type(name, 'fast')
    const alias = dialog.getByLabelText('Public model alias (optional)')
    await user.type(alias, 'model-one')
    expect(dialog.getByRole('alert')).toHaveTextContent('Model alias conflicts')
    await user.clear(alias)
    await user.click(
      dialog.getByRole('checkbox', { name: /model-two.*Backup/ })
    )
    const search = dialog.getByLabelText('Search models or channels')
    await user.type(search, 'Primary')
    expect(dialog.getAllByRole('checkbox')).toHaveLength(2)
    await user.click(
      dialog.getByRole('checkbox', { name: /model-one.*Primary/ })
    )
    await user.click(
      dialog.getByRole('checkbox', { name: /model-two.*Primary/ })
    )
    await user.click(dialog.getByRole('button', { name: 'Create and save' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const saved = (put.mock.calls[0][1] as { config: typeof config }).config
    expect(saved.routing.bindings).toEqual(config.routing.bindings)
    expect(saved.routing.lines[1]).toMatchObject({
      id: 'fast',
      pools: [
        {
          alias: 'fast',
          channels: [
            { id: 2, models: [{ name: 'model-two', position: 1 }] },
            {
              id: 1,
              models: [
                { name: 'model-one', position: 2 },
                { name: 'model-two', position: 3 },
              ],
            },
          ],
        },
      ],
    })
    const nav = within(screen.getByRole('navigation', { name: 'Lines' }))
    expect(nav.getByRole('button', { name: 'fast' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    await user.click(nav.getByRole('button', { name: 'daily' }))
    expect(screen.getByRole('region', { name: 'a' })).toBeInTheDocument()
  })

  it('keeps an existing draft local when creating a line', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const put = vi.spyOn(api, 'put')
    const user = await renderEditor(configFixture(), false, true)
    await user.click(
      await screen.findByRole('button', { name: 'Add model alias' })
    )
    await user.type(screen.getByLabelText('Public model alias'), 'pending')
    await user.click(screen.getByRole('button', { name: 'Add' }))
    await user.click(screen.getByRole('button', { name: 'Quick create' }))
    const dialog = within(await screen.findByRole('dialog'))
    await user.type(dialog.getByLabelText('Line name'), 'local')
    await user.click(
      dialog.getByRole('checkbox', { name: /model-one.*Primary/ })
    )
    await user.click(dialog.getByRole('button', { name: 'Add to draft' }))
    expect(screen.getByRole('region', { name: 'local' })).toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
  })

  it('shows the actual line penalty and saves a status-only change with its observed epoch', async () => {
    const config = configFixture()
    config.policies = { enabled: true, overrides: [] }
    const state = {
      key: 'candidate',
      scope: 'route_candidate',
      line_id: 'daily',
      alias: 'a',
      channel_id: 1,
      model: 'model-one',
      status: 'disabled',
      auto_disabled: true,
      epoch: 11,
    }
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [
          { ...state, key: 'other', line_id: 'default', epoch: 77 },
          state,
        ],
      },
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { config, revision: 8 } },
    })
    const user = await renderEditor(config, false, true)
    expect(
      await screen.findByText('Automatically disabled')
    ).toBeInTheDocument()
    await user.selectOptions(
      screen.getByLabelText('Model health status #1 / model-one'),
      'available'
    )
    expect(put).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/line-manager/config',
        expect.objectContaining({
          expected_revision: 7,
          quick_enable: true,
          candidate_edits: [
            {
              scope: 'route_candidate',
              line_id: 'daily',
              alias: 'a',
              channel_id: 1,
              model: 'model-one',
              epoch: 11,
              status: 'available',
            },
          ],
        })
      )
    )
  })
  it('previews both empty alias pools of a fallback entry line', async () => {
    const config = configFixture()
    const primary = config.routing.lines[0]
    const secondary = structuredClone(primary)
    secondary.id = 'secondary'
    secondary.pools[0].alias = 'b'
    const entry = {
      ...structuredClone(primary),
      id: 'entry',
      fallbacks: [primary.id, secondary.id],
      pools: [primary, secondary].map((line) => ({
        ...line.pools[0],
        channels: [],
      })),
    }
    config.routing.lines.push(secondary, entry)
    config.routing.bindings.global = entry.id
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const user = await renderEditor(config, false, true)
    fireEvent.change(screen.getByLabelText('Minimum samples'), {
      target: { value: '30' },
    })
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    expect(preview).toHaveBeenCalledWith('/api/line-manager/preview', {
      quick_enable: true,
      config: { ...config, health: { ...config.health, min_samples: 30 } },
    })
  })

  it('allows empty lines, empty pools and candidates with no models', () => {
    const config = configFixture()
    const line = config.routing.lines[0]
    line.pools[0].channels[0].models = []
    line.pools.push({ alias: 'unused', mode: 'sequential', channels: [] })
    config.routing.lines.push({ ...line, id: 'default', pools: [] })
    expect(configSchema.parse(config)).toEqual(config)
  })

  it('allows a forwarding alias to reach its channel through nested fallbacks', () => {
    const config = configFixture()
    const line = config.routing.lines[0]
    const target = { ...structuredClone(line), id: 'target' }
    line.pools[0].channels = []
    const relay = {
      ...structuredClone(line),
      id: 'relay',
      fallbacks: ['target'],
    }
    line.fallbacks = ['relay']
    config.routing.lines.push(relay, target)
    expect(configSchema.safeParse(config).success).toBe(true)
  })

  it('publishes the dragged priority and removes only the selected candidate and its local override', async () => {
    const config = configFixture()
    const line = config.routing.lines[0]
    const member = line.pools[0].channels[0]
    member.models.push({ name: 'last', enabled: false })
    line.pools.push({ ...structuredClone(line.pools[0]), alias: 'b' })
    const override = {
      scope: 'candidate' as const,
      line_id: line.id,
      alias: 'a',
      channel_id: member.id,
      model: 'model-two',
      quality: config.quality,
    }
    config.policies = {
      enabled: true,
      overrides: [override, { ...override, alias: 'b' }],
    }
    const expected = structuredClone(config)
    const updated = expected.routing.lines[0].pools[0].channels[0]
    expected.routing.lines[0].pools[0].mode = 'model_priority'
    updated.models = [
      { ...updated.models[0], position: 2 },
      { ...updated.models[2], position: 1 },
    ]
    expected.policies = {
      enabled: true,
      overrides: [{ ...override, alias: 'b' }],
    }
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const publish = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { revision: 8, config: expected } },
    })
    const user = await renderEditor(config, false, true)
    const pool = within(screen.getByRole('region', { name: 'a' }))
    const handle = pool.getByRole('button', {
      name: /Drag to change priority.* last$/,
    })
    const destination = pool.getByText('model-one')
    // jsdom has no layout hit-testing or native pointer capture.
    const hit = Object.getOwnPropertyDescriptor(document, 'elementFromPoint')
    const hitTest = vi.fn().mockReturnValue(destination)
    Object.defineProperty(document, 'elementFromPoint', {
      configurable: true,
      value: hitTest,
    })
    let captured = false
    Object.assign(handle, {
      setPointerCapture: () => {
        captured = true
      },
      releasePointerCapture: () => {
        captured = false
      },
      hasPointerCapture: () => captured,
    })
    const pointer = {
      pointerId: 1,
      button: 0,
      isPrimary: true,
      clientX: 30,
      clientY: 20,
    }
    try {
      // Dropping onto a similarly named chip in another pool is a no-op.
      hitTest.mockReturnValueOnce(
        within(screen.getByRole('region', { name: 'b' })).getByText('model-one')
      )
      fireEvent.pointerDown(handle, pointer)
      fireEvent.pointerUp(handle, pointer)
      expect(pool.getAllByRole('listitem')[0]).toHaveTextContent('model-one')
      fireEvent.pointerDown(handle, pointer)
      fireEvent.pointerMove(handle, pointer)
      fireEvent.pointerUp(handle, pointer)
      expect(pool.getAllByRole('listitem')[0]).toHaveTextContent('last')
    } finally {
      if (hit) Object.defineProperty(document, 'elementFromPoint', hit)
      else Reflect.deleteProperty(document, 'elementFromPoint')
    }
    await user.click(
      pool.getByRole('button', { name: 'Remove model model-two' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await user.click(
      await screen.findByRole('button', { name: 'Publish configuration' })
    )
    expect(publish).toHaveBeenCalledWith('/api/line-manager/config', {
      quick_enable: true,
      expected_revision: 7,
      config: expected,
      note: 'Quick operations',
    })
  })

  it('interleaves two channels under one alias and removes a channel only from its pool', async () => {
    const config = configFixture()
    const pool = config.routing.lines[0].pools[0]
    pool.channels[0].models = ['a', 'b'].map((name) => ({
      name,
      enabled: true,
    }))
    pool.channels.push({
      ...pool.channels[0],
      id: 2,
      models: ['c', 'd'].map((name) => ({ name, enabled: true })),
    })
    config.routing.lines[0].pools.push({
      ...structuredClone(pool),
      alias: 'second',
    })
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const user = await renderEditor(config, false, true)
    const primary = within(screen.getByRole('region', { name: 'a' }))
    await user.click(primary.getByRole('button', { name: 'Move model up d' }))
    await user.click(primary.getByRole('button', { name: 'Move model up d' }))
    const second = within(screen.getByRole('region', { name: 'second' }))
    await user.click(
      second.getByRole('button', { name: 'Remove channel from pool #2' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog')
    const expected = structuredClone(config)
    const [ranked, other] = expected.routing.lines[0].pools
    ranked.mode = 'model_priority'
    const names = ['a', 'd', 'b', 'c']
    for (const channel of ranked.channels) {
      for (const model of channel.models) {
        model.position = names.indexOf(model.name) + 1
      }
    }
    other.channels.pop()
    expect(preview).toHaveBeenCalledWith('/api/line-manager/preview', {
      quick_enable: true,
      config: expected,
    })
  })

  it('supports keyboard priority changes and adding a candidate after removing the last chip', async () => {
    const user = await renderEditor(configFixture(), false, true)
    const pool = within(screen.getByRole('region', { name: 'a' }))
    const handle = pool.getByRole('button', {
      name: /Drag to change priority.* model-two$/,
    })
    handle.focus()
    await user.keyboard('{ArrowLeft}')
    expect(pool.getAllByRole('listitem')[0]).toHaveTextContent('model-two')
    await user.click(
      pool.getByRole('button', { name: 'Remove model model-one' })
    )
    await user.click(
      pool.getByRole('button', { name: 'Remove model model-two' })
    )
    expect(pool.getByRole('textbox')).toBeVisible()
    await user.click(pool.getByRole('button', { name: 'model-one' }))
    expect(
      pool.getByRole('switch', {
        name: /Model enabled.*model-one$/,
        checked: true,
      })
    ).toBeVisible()
  })

  it('disables a shared channel on just the selected line and keeps other candidates as fallbacks', async () => {
    const config = configFixture()
    const line = config.routing.lines[0]
    const pool = line.pools[0]
    pool.channels.push({
      ...structuredClone(pool.channels[0]),
      id: 2,
      priority: 3,
    })
    line.pools.push({ ...structuredClone(pool), alias: 'b' })
    config.routing.lines.push({ ...structuredClone(line), id: 'untouched' })
    const original = structuredClone(config)
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const user = await renderEditor(config, false, true)
    const preferred = within(screen.getByRole('region', { name: 'a' }))
    await user.selectOptions(
      preferred.getByLabelText('Move together'),
      'channel'
    )
    await user.click(
      preferred.getAllByRole('button', { name: 'Move channel up #2 Backup' })[0]
    )
    await user.click(
      preferred.getAllByRole('button', {
        name: 'Disable this channel in all pools of this line',
      })[0]
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog')
    const expected = original.routing.lines[0]
    for (const p of expected.pools) p.channels[0].enabled = false
    expected.pools[0].mode = 'model_priority'
    for (const ch of expected.pools[0].channels) {
      ch.models.forEach((model, i) => {
        model.position = (ch.id === 2 ? 1 : 3) + i
      })
    }
    expect(preview).toHaveBeenCalledWith('/api/line-manager/preview', {
      quick_enable: true,
      config: original,
    })
  })
  it('publishes quick thresholds, line attempt counts and scoped settings in one draft', async () => {
    const config = configFixture()
    const expected = structuredClone(config)
    expected.health.min_samples = 30
    expected.quality.min_output_tokens = 12
    expected.routing.lines[0].budget.total = 8
    expected.policies = {
      enabled: true,
      overrides: [
        {
          scope: 'alias',
          line_id: 'daily',
          alias: 'a',
          quality: { ...expected.quality, min_output_tokens: 3 },
        },
      ],
    }
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const publish = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { revision: 8, config: expected } },
    })
    const user = await renderEditor(config, false, true)
    fireEvent.change(screen.getByLabelText('Minimum samples'), {
      target: { value: '30' },
    })
    fireEvent.change(screen.getByLabelText('Minimum output tokens'), {
      target: { value: '12' },
    })
    await user.click(screen.getByRole('button', { name: 'Attempt budget' }))
    fireEvent.change(screen.getByLabelText('Total attempts'), {
      target: { value: '8' },
    })
    await user.click(
      screen.getByRole('tab', { name: 'Scoped health policies' })
    )
    await user.click(screen.getByRole('button', { name: 'a' }))
    await user.click(screen.getByRole('button', { name: 'Customize rule' }))
    fireEvent.change(screen.getByLabelText('Minimum output tokens'), {
      target: { value: '3' },
    })
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await user.click(
      await screen.findByRole('button', { name: 'Publish configuration' })
    )
    expect(publish).toHaveBeenCalledWith('/api/line-manager/config', {
      quick_enable: true,
      expected_revision: 7,
      config: expected,
      note: 'Quick operations',
    })
  })

  it('saves and applies a template to selected aliases and removes empty candidate overrides', async () => {
    const cfg = configFixture()
    const pool = cfg.routing.lines[0].pools[0]
    cfg.routing.lines[0].pools.push({ ...structuredClone(pool), alias: 'b' })
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { expected_revision: 7, impacts: [] } },
    })
    const user = await renderEditor(cfg, false, true)
    await user.click(
      screen.getByRole('tab', { name: 'Scoped health policies' })
    )
    await user.click(screen.getByRole('button', { name: 'a' }))
    await user.selectOptions(
      screen.getByLabelText('Configuration target'),
      screen.getByRole('option', { name: '#1 / model-one' })
    )
    await user.click(screen.getByRole('button', { name: 'Customize rule' }))
    fireEvent.change(screen.getByLabelText('Minimum output tokens'), {
      target: { value: '17' },
    })
    await user.type(screen.getByLabelText('Template name'), 'sample')
    await user.click(
      screen.getByRole('button', { name: 'Save effective rules as template' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Use inherited policy' })
    )
    expect(
      screen.getByRole('button', { name: 'Restore defaults' })
    ).toBeDisabled()
    await user.click(screen.getByText(/Apply to multiple entries/))
    await user.click(screen.getByRole('checkbox', { name: 'a' }))
    await user.click(screen.getByRole('checkbox', { name: 'b' }))
    await user.click(
      screen.getByRole('button', { name: /Apply to selected entries/ })
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await waitFor(() =>
      expect(preview).toHaveBeenCalledWith(
        '/api/line-manager/preview',
        expect.objectContaining({
          config: expect.objectContaining({
            policies: expect.objectContaining({
              templates: [
                expect.objectContaining({
                  name: 'sample',
                  policy: expect.objectContaining({
                    quality: expect.objectContaining({ min_output_tokens: 17 }),
                  }),
                }),
              ],
              overrides: ['a', 'b'].map((alias) =>
                expect.objectContaining({
                  scope: 'alias',
                  alias,
                  quality: expect.objectContaining({ min_output_tokens: 17 }),
                })
              ),
            }),
          }),
        })
      )
    )
  })
  it('blocks quick publication when the output token maximum is below the minimum', async () => {
    const post = vi.spyOn(api, 'post')
    const user = await renderEditor(configFixture(), false, true)
    fireEvent.change(screen.getByLabelText('Minimum output tokens'), {
      target: { value: '12' },
    })
    fireEvent.change(screen.getByLabelText('Maximum output tokens'), {
      target: { value: '10' },
    })
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    expect(
      await screen.findByText('Maximum tokens must not be below minimum tokens')
    ).toBeVisible()
    expect(screen.getByLabelText('Maximum output tokens')).toHaveAttribute(
      'aria-invalid',
      'true'
    )
    expect(post).not.toHaveBeenCalled()
  })

  it('switches channel and model settings in one compact publication', async () => {
    const config = configFixture()
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const publish = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { revision: 8, config } },
    })
    const user = await renderEditor(config, false, true)
    expect(screen.queryByText('Advanced JSON')).not.toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Replace channel #1'), '2')
    await user.click(
      screen.getByRole('switch', { name: 'Candidate enabled #2' })
    )
    await user.click(
      screen.getByRole('switch', { name: /Model enabled.*model-one$/ })
    )
    await user.click(screen.getByRole('button', { name: 'Models' }))
    fireEvent.change(screen.getByRole('textbox', { name: /Add models/ }), {
      target: { value: 'other,other\nthird' },
    })
    await user.click(screen.getByRole('button', { name: 'Add model' }))
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await user.click(
      await screen.findByRole('button', { name: 'Publish configuration' })
    )
    expect(preview).toHaveBeenCalledTimes(1)
    const changed = structuredClone(config)
    const channel = changed.routing.lines[0].pools[0].channels[0]
    channel.id = 2
    channel.enabled = false
    channel.models[0].enabled = false
    channel.models.push(
      { name: 'other', enabled: true },
      { name: 'third', enabled: true }
    )
    expect(publish).toHaveBeenCalledWith('/api/line-manager/config', {
      quick_enable: true,
      expected_revision: 7,
      config: changed,
      note: 'Quick operations',
    })
  })
  it('replaces only the selected pool slot before impact preview', async () => {
    const config = configFixture()
    config.routing.bindings = {
      global: '',
      groups: { team: 'daily' },
      tokens: {},
    }
    const unused = structuredClone(config.routing.lines[0])
    unused.id = 'default'
    unused.pools[0].channels[0].models = []
    config.routing.lines.push(unused)
    const original = config.routing.lines[0].pools[0]
    config.routing.lines[0].pools.push({
      ...structuredClone(original),
      alias: 'b',
    })
    const preview = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { impacts: [], warnings: [] } },
    })
    const publish = vi.spyOn(api, 'put')
    const user = await renderEditor(config, true)
    await user.selectOptions(
      screen.getByLabelText('Line / alias / channel'),
      JSON.stringify(['daily', 'a', 1])
    )
    await user.selectOptions(screen.getByLabelText('Replacement channel'), '2')
    await user.click(screen.getByRole('button', { name: 'Apply to draft' }))
    expect(publish).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', { name: 'Preview and publish' })
    )
    await screen.findByRole('dialog', { name: 'Review configuration impact' })
    const updated = structuredClone(config.routing.lines[0].pools)
    updated[0].channels[0].id = 2
    expect(preview).toHaveBeenCalledWith('/api/line-manager/preview', {
      config: expect.objectContaining({
        routing: expect.objectContaining({
          lines: [expect.objectContaining({ pools: updated }), unused],
        }),
      }),
    })
  })

  it('shows a runtime penalty even when the line configuration remains enabled', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: String(url).endsWith('/states')
          ? [
              {
                key: 'model:1:model-one',
                scope: 'model',
                channel_id: 1,
                model: 'model-one',
                status: 'disabled',
                reason: 'output_tokens_below_minimum',
              },
            ]
          : { items: [], total: 0 },
      },
    }))
    const user = await renderEditor()
    await user.click(screen.getByRole('tab', { name: 'Quick operations' }))
    expect(await screen.findByText('Runtime health')).toBeInTheDocument()
    expect(
      await screen.findByText('output_tokens_below_minimum')
    ).toBeInTheDocument()
  })
  it('copies an independent line without copying bindings or changing original models', () => {
    const original = configFixture()
    const copy = copyLine(original, 'daily')
    expect(copy.routing.lines.map((line) => line.id)).toEqual([
      'daily',
      'daily-copy-1',
    ])
    copy.routing.lines[1].pools[0].channels[0].models[0].name =
      'different-explicit-model'
    expect(copy.routing.lines[0].pools[0].channels[0].models[0].name).toBe(
      'model-one'
    )
    expect(original.routing.lines).toHaveLength(1)
    expect(copy.routing.bindings).toEqual(original.routing.bindings)
    expect(copyLine(copy, 'daily').routing.lines[2].id).toBe('daily-copy-2')
  })

  it('rejects an invalid batch without partially changing selected candidates', () => {
    const original = configFixture()
    const before = structuredClone(original)
    const selected = [{ lineID: 'daily', alias: 'a', channelID: 1 }]
    expect(() =>
      patchCandidates(original, selected, { weight: -1, enabled: false })
    ).toThrow()
    expect(original).toEqual(before)
    expect(() =>
      patchCandidates(
        original,
        [...selected, { lineID: 'missing', alias: 'a', channelID: 1 }],
        { weight: 7 }
      )
    ).toThrow('A selected candidate no longer exists')
    expect(original).toEqual(before)
    const applied = patchCandidates(original, selected, {
      weight: 7,
      enabled: false,
    })
    expect(applied.routing.lines[0].pools[0].channels[0]).toMatchObject({
      weight: 7,
      enabled: false,
    })
  })

  it('restores matching routing lines while preserving bindings and unrelated lines by default', () => {
    const config = copyLine(configFixture(), 'daily')
    const preset = configFixture().routing
    preset.bindings.global = 'daily'
    preset.bindings.tokens = { '17': 'daily' }
    preset.lines[0].pools[0].channels[0].weight = 9
    config.routing.bindings.global = 'daily-copy-1'
    const restored = restoreRouting(config, preset, false)
    expect(restored.routing.bindings).toEqual(config.routing.bindings)
    expect(restored.routing.lines).toHaveLength(2)
    expect(restored.routing.lines[0].pools[0].channels[0].weight).toBe(9)
    expect(restoreRouting(config, preset, true).routing.bindings).toEqual(
      preset.bindings
    )
  })

  it('applies weighted and primary strategies without changing disabled flags or actual models', () => {
    const config = configFixture()
    const pool = config.routing.lines[0].pools[0]
    pool.channels.push({
      ...structuredClone(pool.channels[0]),
      id: 2,
      enabled: false,
    })
    const weighted = applyLineStrategy(config, 'daily', 'first').routing
      .lines[0].pools[0]
    expect(weighted.mode).toBe('weighted')
    expect(weighted.channels.map((channel) => channel.weight)).toEqual([4, 1])
    const primary = applyLineStrategy(config, 'daily', 'primary').routing
      .lines[0].pools[0]
    expect(primary.channels.map((channel) => channel.priority)).toEqual([
      100, 0,
    ])
    expect(primary.channels[1].enabled).toBe(false)
    expect(primary.channels[0].models).toEqual(pool.channels[0].models)
  })

  it('keeps v1.5 policy, probe, retention and notification settings when validating a publish draft', () => {
    const config = configFixture()
    config.policies = {
      enabled: true,
      overrides: [
        {
          scope: 'line',
          line_id: 'daily',
          quality: { ...config.quality, min_output_tokens: 20 },
        },
      ],
    }
    config.probes = {
      timezone: 'Asia/Shanghai',
      daily_calls: 20,
      daily_tokens: 10000,
      daily_cost_micros: 0,
      target_daily_calls: 5,
      target_daily_tokens: 5000,
      target_daily_cost_micros: 0,
      max_output_tokens: 64,
      input_token_reserve: 4096,
    }
    config.diagnostics = {
      enabled: false,
      detail_days: 30,
      summary_days: 90,
      batch_size: 500,
    }
    config.notifications = {
      ...config.notifications,
      enabled: true,
      groups: [
        {
          id: 'ops',
          name: 'Ops',
          enabled: true,
          recipients: ['ops@example.com'],
          events: ['automatic_penalty'],
        },
      ],
      events: [],
      merge_window_seconds: 300,
      max_per_minute: 10,
    }
    expect(configSchema.parse(config)).toEqual(config)
  })

  it('rejects model names above 200 UTF8 bytes without silently rewriting them', () => {
    const config = configFixture()
    config.routing.lines[0].pools[0].channels[0].models[0].name = '模'.repeat(
      67
    )
    expect(configSchema.safeParse(config).success).toBe(false)
    config.routing.lines[0].pools[0].channels[0].models[0].name = '模'.repeat(
      66
    )
    expect(configSchema.safeParse(config).success).toBe(true)
  })

  it('saves real model priority independently of the alias and bindings', async () => {
    const config = configFixture()
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { config, revision: 8 } },
    })
    const user = await renderEditor(config, false, true)
    await user.click(screen.getByRole('tab', { name: 'Real models' }))
    await user.click(
      screen.getByRole('button', { name: 'Move up model-one Backup' })
    )
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/line-manager/config',
        expect.objectContaining({
          config: expect.objectContaining({
            model_order: { 'model-one': [2, 1] },
            routing: config.routing,
          }),
        })
      )
    )
  })

  it('shows unavailable preset references and omits legacy binding controls', async () => {
    const routing = configFixture().routing
    routing.lines[0].pools[0].channels[0].id = 999
    const preset = {
      id: 3,
      name: 'Backup',
      description: '',
      visibility: 'private',
      owner_id: 1,
      source_revision: 2,
      favorite: false,
      can_delete: true,
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: String(url).endsWith('/presets/3')
          ? { preset, routing }
          : { items: [preset], total: 1 },
      },
    }))
    const put = vi.spyOn(api, 'put')
    const user = await renderEditor()
    await user.click(screen.getByRole('tab', { name: 'Quick operations' }))
    await user.click(screen.getByRole('button', { name: 'Routing presets' }))
    await user.click(
      await screen.findByRole('button', { name: 'Review restoration' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Review preset restoration',
    })
    expect(
      within(dialog).queryByRole('checkbox', {
        name: 'Also replace global, group and token bindings',
      })
    ).not.toBeInTheDocument()
    expect(within(dialog).getByText('daily / a / #999')).toBeVisible()
    await user.click(
      within(dialog).getByRole('button', { name: 'Restore to draft' })
    )
    expect(put).not.toHaveBeenCalled()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Review preset restoration' })
      ).not.toBeInTheDocument()
    )
  })

  it('filters real models by channel or model name', async () => {
    const user = await renderEditor()
    await user.click(screen.getByRole('tab', { name: 'Real models' }))
    const input = screen.getByLabelText('Search models...')
    fireEvent.change(input, { target: { value: 'Primary' } })
    expect(screen.getByText('model-one')).toBeVisible()
    fireEvent.change(input, { target: { value: 'model-two' } })
    expect(screen.queryByText('model-one')).not.toBeInTheDocument()
    expect(screen.getByText('model-two')).toBeVisible()
  })
})
