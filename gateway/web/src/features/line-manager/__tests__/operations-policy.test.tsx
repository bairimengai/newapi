import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { OperationsPolicyForm } from '../components/operations-policy-form'
import {
  setPolicy,
  policyFor,
  switchCandidate,
  type Target,
} from '../operations-policy'
import { configFixture } from './fixtures'

const alias: Target = { scope: 'alias', line_id: 'daily', alias: 'a' }
const candidate: Target = {
  ...alias,
  scope: 'candidate',
  channel_id: 1,
  model: 'model-one',
}
describe('quick operator policies', () => {
  it('preserves an individual probe-only policy until overwrite is selected', () => {
    const base = configFixture()
    const inspect = {
      ...base.recovery,
      enabled: true,
      mode: 'inspect' as const,
    }
    const local = setPolicy(base, candidate, { recovery: inspect }, false)
    const paused = { ...base.recovery, enabled: false }
    const global = setPolicy(local, undefined, { recovery: paused }, false)
    expect(policyFor(global, candidate).recovery).toEqual(inspect)
    expect(
      policyFor(setPolicy(global, alias, { recovery: paused }, true), candidate)
        .recovery
    ).toEqual(paused)
    expect(base.policies).toBeUndefined()
  })
  it('switches the preferred model while preserving or disabling the old one as selected', () => {
    const pool = configFixture().routing.lines[0].pools[0]
    for (const stop of [true, false]) {
      const changed = switchCandidate(pool, 1, 'model-two', stop, {
        id: 1,
        name: 'model-one',
      })
      expect(changed.channels[0].models[0].enabled).toBe(!stop)
      expect(changed.channels[0].models[1].position).toBe(1)
    }
  })
  it('offers all three probe modes and submits a candidate-only change', () => {
    const apply = vi.fn()
    render(
      <OperationsPolicyForm
        config={configFixture()}
        target={candidate}
        onApply={apply}
        disabled={false}
      />
    )
    fireEvent.change(screen.getByLabelText('Policy settings'), {
      target: { value: 'recovery' },
    })
    const mode = screen.getByLabelText('Probe mode')
    fireEvent.change(mode, { target: { value: 'inspect' } })
    fireEvent.click(screen.getByRole('button', { name: /Apply/ }))
    expect(apply.mock.calls[0][0].policies.overrides[0]).toMatchObject({
      ...candidate,
      recovery: { enabled: true, mode: 'inspect' },
    })
  })
})
