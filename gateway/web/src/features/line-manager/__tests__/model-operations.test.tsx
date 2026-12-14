import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState, type ComponentProps } from 'react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelOperations } from '../components/model-operations'
import { configFixture, nativeChannels } from './fixtures'

function OperationsHarness(
  props: Pick<
    ComponentProps<typeof ModelOperations>,
    'snapshot' | 'channels' | 'onSaved'
  >
) {
  const [query, setQuery] = useState('')
  const [page, onPage] = useState(1)
  return (
    <ModelOperations
      {...props}
      page={page}
      onPage={onPage}
      query={query}
      anomalies={false}
      onFilters={setQuery}
    />
  )
}
it('previews the site-wide probe pause and publishes only that flag at the observed revision', async () => {
  const cfg = configFixture()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/states')
        ? []
        : { items: [], samples: 0, failures: 0 },
    },
  }))
  const saved = vi.fn()
  const publish = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: {
        revision: 8,
        config: { ...cfg, automatic_probes_paused: true },
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <OperationsHarness
        snapshot={{ config: cfg, revision: 7 }}
        channels={nativeChannels}
        onSaved={saved}
      />
    </QueryClientProvider>
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'Pause automatic probes' })
  )
  expect(publish).not.toHaveBeenCalled()
  fireEvent.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Apply' })
  )
  await waitFor(() => expect(saved).toHaveBeenCalled())
  expect(publish).toHaveBeenCalledWith(
    '/api/line-manager/config',
    expect.objectContaining({
      expected_revision: 7,
      config: { ...cfg, automatic_probes_paused: true },
    })
  )
  view.unmount()
  client.clear()
})

it('finds a long upstream model beyond the first candidate page and keeps its original rank', async () => {
  const cfg = configFixture()
  const pool = cfg.routing.lines[0].pools[0]
  cfg.routing.lines[0].pools.push({ ...structuredClone(pool), alias: 'second' })
  const needle = `provider-${'segment-'.repeat(18)}unique-tail`
  pool.channels[0].models = Array.from({ length: 37 }, (_, i) => ({
    name: i === 36 ? needle : `model-${i}`,
    enabled: true,
  }))
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/states')
        ? []
        : { items: [], samples: 0, failures: 0 },
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <OperationsHarness
        snapshot={{ config: cfg, revision: 1 }}
        channels={nativeChannels}
        onSaved={vi.fn()}
      />
    </QueryClientProvider>
  )
  const [first, second] = screen.getAllByRole('button', {
    name: /Available candidates/,
    expanded: false,
  })
  fireEvent.click(first)
  expect(first.getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(second)
  expect(first.getAttribute('aria-expanded')).toBe('false')
  expect(second.getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(second)
  expect(second.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByRole('button', { name: 'Probe now' })).toBeNull()
  fireEvent.click(first)
  expect(screen.queryByText(needle, { exact: false })).toBeNull()
  fireEvent.change(screen.getByRole('textbox', { name: 'Search models' }), {
    target: { value: 'unique-tail' },
  })
  expect(await screen.findByTitle(`Primary / ${needle}`)).toBeTruthy()
  expect(
    (
      screen.getByRole('button', {
        name: 'Move model down',
      }) as HTMLButtonElement
    ).disabled
  ).toBe(true)
  view.unmount()
  client.clear()
})
