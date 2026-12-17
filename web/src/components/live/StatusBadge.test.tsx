import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AS_OF, status } from '../../test/liveData'
import { StatusBadge } from './StatusBadge'

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.parse(AS_OF) + 12_000)
})
afterEach(() => {
  vi.useRealTimers()
})

const badge = () => screen.getByRole('status', { name: 'Live feed status' })

describe('StatusBadge', () => {
  it.each([
    ['live', 'Live', 'live-state-live'],
    ['delayed', 'Delayed', 'live-state-delayed'],
    ['down', 'Down', 'live-state-down'],
    ['no_data', 'No data', 'live-state-no_data'],
  ] as const)('shows the %s state as a coloured label', (state, label, className) => {
    render(<StatusBadge status={status({ state })} connection="open" clockOffsetMs={0} />)
    expect(screen.getByText(label)).toHaveClass('live-state', className)
  })

  it('shows the source and a Simulated tag only for simulated data', () => {
    const { rerender } = render(<StatusBadge status={status()} connection="open" clockOffsetMs={0} />)
    expect(badge()).toHaveTextContent('replay')
    expect(screen.getByText('Simulated')).toBeInTheDocument()
    rerender(<StatusBadge status={status({ source: 'adsblol', simulated: false })} connection="open" clockOffsetMs={0} />)
    expect(badge()).toHaveTextContent('adsblol')
    expect(screen.queryByText('Simulated')).not.toBeInTheDocument()
  })

  it('ticks "Updated N s ago" locally, corrected for the clock offset', () => {
    render(<StatusBadge status={status()} connection="open" clockOffsetMs={2000} />)
    expect(badge()).toHaveTextContent('Updated 10 s ago')
    act(() => vi.advanceTimersByTime(3000))
    expect(badge()).toHaveTextContent('Updated 13 s ago')
  })

  it('says Reconnecting… while the stream is down', () => {
    render(<StatusBadge status={status()} connection="reconnecting" clockOffsetMs={0} />)
    expect(badge()).toHaveTextContent('Reconnecting…')
  })

  it('shows "No data" before any status has arrived', () => {
    render(<StatusBadge status={null} connection="connecting" clockOffsetMs={0} />)
    expect(badge()).toHaveTextContent('No data')
    expect(badge()).toHaveTextContent('Connecting…')
    expect(badge()).not.toHaveTextContent('Updated')
  })
})
