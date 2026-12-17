import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { createMockFetch } from '../mocks/handlers'
import { mockSnapshot } from '../mocks/live'
import { installFakeEventSource, type FakeEventSource } from '../test/fakeEventSource'
import { aircraft, snapshot, status } from '../test/liveData'
import { renderWithProviders } from '../test/render'

let ES: typeof FakeEventSource
beforeEach(() => {
  ES = installFakeEventSource()
})

/** Renders /live and pushes a first status + snapshot through the stream. */
async function renderLive(items = [aircraft('f00001', { callsign: 'DUMMY1' }), aircraft('f00002', { callsign: 'DUMMY2', on_ground: true, altitude_m: 0 })]) {
  const user = userEvent.setup()
  renderWithProviders(<App />, '/live')
  await waitFor(() => expect(ES.instances).toHaveLength(1))
  const es = ES.latest()
  es.open()
  es.emit('status', status())
  es.emit('snapshot', snapshot(items))
  await screen.findByRole('table', { name: 'Aircraft' })
  return { user, es }
}

const tableRows = () => within(screen.getByRole('table', { name: 'Aircraft' })).getAllByRole('row').slice(1)
const panel = () => screen.queryByRole('region', { name: /DUMMY|^f0/ })

describe('Live page', () => {
  it('is linked as "Live" in the header nav', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />)
    await user.click(screen.getByRole('link', { name: 'Live' }))
    // First test in the file: it pays for the cold import of the lazy page
    // chunk, which can take seconds when the machine is busy.
    expect(await screen.findByRole('status', { name: 'Live feed status' }, { timeout: 10_000 })).toBeInTheDocument()
  })

  it('lists the snapshot in the table, with the attribution for the source', async () => {
    await renderLive()
    expect(tableRows().map((r) => within(r).getAllByRole('cell')[0].textContent)).toEqual(['DUMMY1', 'DUMMY2'])
    expect(screen.getByText('2 aircraft')).toBeInTheDocument()
    expect(screen.getByText('Simulated traffic')).toBeInTheDocument()
  })

  it('searches by callsign or icao24', async () => {
    const { user } = await renderLive()
    await user.type(screen.getByRole('searchbox', { name: 'Search aircraft' }), 'f00002')
    expect(tableRows()).toHaveLength(1)
    await user.clear(screen.getByRole('searchbox', { name: 'Search aircraft' }))
    await user.type(screen.getByRole('searchbox', { name: 'Search aircraft' }), 'dummy1')
    expect(tableRows().map((r) => within(r).getAllByRole('cell')[1].textContent)).toEqual(['f00001'])
  })

  it('shows 50 rows at a time', async () => {
    await renderLive(Array.from({ length: 120 }, (_, i) => aircraft(`f0${String(i).padStart(4, '0')}`)))
    expect(tableRows()).toHaveLength(50)
    expect(screen.getByRole('button', { name: 'Show more (70 hidden)' })).toBeInTheDocument()
  })

  it('selects an aircraft from a table row and shows its details', async () => {
    const { user } = await renderLive()
    await user.click(tableRows()[0])
    const details = await screen.findByRole('region', { name: 'DUMMY1' })
    expect(details).toHaveTextContent('f00001')
    expect(details).toHaveTextContent('10,000 m')
    expect(details).toHaveTextContent('230 m/s (447 kn)')
    expect(details).toHaveTextContent('270°')
    expect(details).toHaveTextContent('-2.5 m/s')
    expect(tableRows()[0]).toHaveAttribute('aria-selected', 'true')
    expect(tableRows()[1]).toHaveAttribute('aria-selected', 'false')
    // Keyboard: Enter on a focused row selects it too.
    tableRows()[1].focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('region', { name: 'DUMMY2' })).toHaveTextContent('Yes')
  })

  it('updates the panel with each snapshot and says when the aircraft is no longer reported', async () => {
    const { user, es } = await renderLive()
    await user.click(tableRows()[0])
    es.emit('snapshot', snapshot([aircraft('f00001', { callsign: 'DUMMY1', altitude_m: 9000 })], { poll_id: 2 }))
    expect(screen.getByRole('region', { name: 'DUMMY1' })).toHaveTextContent('9,000 m')
    expect(screen.queryByText(/No longer reported/)).not.toBeInTheDocument()

    es.emit('snapshot', snapshot([aircraft('f00002')], { poll_id: 3 }))
    const details = screen.getByRole('region', { name: 'DUMMY1' })
    expect(within(details).getByRole('note')).toHaveTextContent('No longer reported')
    expect(details).toHaveTextContent('9,000 m') // the last values are kept
  })

  it('closes the panel with Escape or the button', async () => {
    const { user } = await renderLive()
    await user.click(tableRows()[0])
    expect(panel()).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(panel()).not.toBeInTheDocument()
    await user.click(tableRows()[0])
    await user.click(screen.getByRole('button', { name: 'Close details' }))
    expect(panel()).not.toBeInTheDocument()
  })

  it('fetches the track of the selected aircraft and refetches it on a new snapshot', async () => {
    const mock = createMockFetch()
    const fetchSpy = vi.fn(mock)
    vi.stubGlobal('fetch', fetchSpy)
    const fleet = mockSnapshot()
    const { user, es } = await renderLive(fleet.items)
    const target = fleet.items[0]
    await user.click(tableRows().find((r) => r.textContent?.includes(target.icao24))!)
    expect(await screen.findByText(/^Track: \d+ positions in the last 2 h\.$/)).toBeInTheDocument()

    const trackCalls = () =>
      fetchSpy.mock.calls.filter(([req]) => (req as Request).url.includes(`/live/aircraft/${target.icao24}/track?since_s=7200`))
    expect(trackCalls()).toHaveLength(1)
    es.emit('snapshot', { ...fleet, poll_id: (fleet.poll_id ?? 0) + 1 })
    await waitFor(() => expect(trackCalls()).toHaveLength(2))
  })

  it('says so when there is no track', async () => {
    const { user } = await renderLive()
    await user.click(tableRows()[0]) // f00001 is not in the mock fleet: 404
    expect(await screen.findByText('No track in the last 2 h.')).toBeInTheDocument()
  })

  it('filters by area: presets and radius reopen the stream with the filter', async () => {
    const { user } = await renderLive()
    expect(ES.latest().url).toBe('/api/v1/live/stream')
    const area = screen.getByRole('combobox', { name: 'Area' })
    expect(area).toHaveValue('world')
    expect(screen.queryByRole('group', { name: 'Radius' })).not.toBeInTheDocument()

    await user.selectOptions(area, 'europe')
    await waitFor(() => expect(ES.latest().url).toBe('/api/v1/live/stream?lat=50&lon=10&radius_km=1000'))
    expect(ES.instances.filter((e) => !e.closed)).toHaveLength(1) // the old stream was closed

    await user.click(within(screen.getByRole('group', { name: 'Radius' })).getByRole('button', { name: '250 km' }))
    await waitFor(() => expect(ES.latest().url).toBe('/api/v1/live/stream?lat=50&lon=10&radius_km=250'))
    // Until the new stream's first snapshot, the old picture stays drawn
    // (no empty flash) but the count doesn't claim it is this area's.
    expect(screen.getByText('Loading area…')).toBeInTheDocument()
    expect(tableRows()).toHaveLength(2)
    ES.latest().open()
    ES.latest().emit('snapshot', snapshot([aircraft('f00001', { callsign: 'DUMMY1' })]))
    expect(await screen.findByText('1 aircraft in this area')).toBeInTheDocument()

    await user.selectOptions(area, 'world')
    await waitFor(() => expect(ES.latest().url).toBe('/api/v1/live/stream'))
  })

  it('opens a shared link on its area, shown as a picked point', async () => {
    renderWithProviders(<App />, '/live?lat=31.25&lon=34.79&r=500')
    await waitFor(() => expect(ES.latest().url).toBe('/api/v1/live/stream?lat=31.25&lon=34.79&radius_km=500'))
    expect(screen.getByRole('combobox', { name: 'Area' })).toHaveDisplayValue('Picked point (31.3°, 34.8°)')
    expect(within(screen.getByRole('group', { name: 'Radius' })).getByRole('button', { name: '500 km' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
  })

  it('draws the three charts from the history and the snapshot', async () => {
    await renderLive()
    for (const name of ['Aircraft over the last hour (all areas)', 'Poll health (all areas, per 5 minutes)', 'Altitude distribution (1,000 m bands)']) {
      expect(await screen.findByText(name)).toBeInTheDocument()
    }
    expect(screen.getByText(/1 on the ground; 1 airborne with a known altitude/)).toBeInTheDocument()
  })

  it('without WebGL, shows the notice and the rest still works', async () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
    await renderLive()
    expect(screen.getByRole('note')).toHaveTextContent('The 3D globe needs WebGL')
    expect(screen.queryByTestId('globe')).not.toBeInTheDocument()
    expect(tableRows()).toHaveLength(2)
    expect(screen.getByRole('status', { name: 'Live feed status' })).toHaveTextContent('Live')
  })
})
