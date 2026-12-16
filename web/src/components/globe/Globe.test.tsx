import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import App from '../../App'
import { detectWebGL } from '../../lib/webgl'
import { renderWithProviders } from '../../test/render'
import type { GlobeData } from './arcs'
import { capArcs } from './arcs'
import { Globe } from './Globe'

const noWebGL = () => vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)

const many = (n: number): GlobeData => ({
  arcs: Array.from({ length: n }, (_, i) => ({
    id: `a${i}`,
    startLat: 0,
    startLng: 0,
    endLat: i,
    endLng: i,
    weight: i % 7 === 0 ? 3 : 1,
    label: `arc ${i}`,
  })),
  points: [
    { id: 'O', code: 'O', lat: 0, lng: 0, role: 'origin', label: '' },
    ...Array.from({ length: n }, (_, i) => ({ id: `p${i}`, code: `p${i}`, lat: i, lng: i, role: 'other' as const, label: '' })),
  ],
})

describe('WebGL detection', () => {
  it('is true when a WebGL context can be created', () => {
    expect(detectWebGL()).toBe(true) // the setup stub
  })

  it('is false when the browser has none', () => {
    noWebGL()
    expect(detectWebGL()).toBe(false)
  })

  it('is false when getContext throws', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(() => {
      throw new Error('blocked')
    })
    expect(detectWebGL()).toBe(false)
  })

  it('without WebGL, shows a notice instead of the globe and the page still works', async () => {
    noWebGL()
    renderWithProviders(<App />, '/?airport=TLV')
    expect(await screen.findByRole('list', { name: 'Destinations' })).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('The 3D globe needs WebGL')
    expect(screen.queryByTestId('globe')).not.toBeInTheDocument()
    expect(screen.getByText('Globe unavailable (no WebGL)')).toBeInTheDocument()
  })
})

describe('Globe on/off toggle', () => {
  it('turns the globe off and on, and remembers the choice', async () => {
    const user = userEvent.setup()
    const { unmount } = renderWithProviders(<App />, '/?airport=TLV')
    expect(await screen.findByTestId('globe')).toBeInTheDocument()

    const toggle = screen.getByRole('button', { name: 'Globe on' })
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    await user.click(toggle)
    expect(screen.queryByTestId('globe')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Globe off' })).toHaveAttribute('aria-pressed', 'false')
    expect(localStorage.getItem('contrail.globe')).toBe('off')
    // Tables-only mode: the side panel still lists the destinations.
    expect(await screen.findByRole('list', { name: 'Destinations' })).toBeInTheDocument()

    unmount()
    renderWithProviders(<App />, '/?airport=TLV')
    expect(screen.getByRole('button', { name: 'Globe off' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Turn globe on' }))
    expect(await screen.findByTestId('globe')).toBeInTheDocument()
    expect(localStorage.getItem('contrail.globe')).toBe('on')
  })
})

describe('arc cap', () => {
  it('keeps the heaviest arcs and the points they use', () => {
    const capped = capArcs(many(1000), 300)
    expect(capped.totalArcs).toBe(1000)
    expect(capped.arcs).toHaveLength(300)
    expect(capped.arcs.slice(0, 143).every((a) => a.weight === 3)).toBe(true) // 143 arcs have weight 3
    expect(capped.points).toHaveLength(301) // origin + one end per arc
  })

  it('leaves small sets alone', () => {
    const data = many(5)
    expect(capArcs(data)).toEqual({ ...data, totalArcs: 5 })
  })

  it('tells the user when arcs are hidden', async () => {
    renderWithProviders(<Globe data={many(400)} />)
    const arcs = await screen.findByRole('list', { name: 'Globe arcs' })
    expect(within(arcs).getAllByRole('listitem')).toHaveLength(300)
    expect(screen.getByText('Showing the 300 busiest of 400 routes')).toBeInTheDocument()
  })
})
