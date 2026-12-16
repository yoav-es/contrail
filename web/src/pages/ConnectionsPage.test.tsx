import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import App from '../App'
import { renderWithProviders } from '../test/render'

const paths = () =>
  within(screen.getByRole('list', { name: 'Itineraries' }))
    .getAllByRole('button')
    .map((b) => b.querySelector('.code')!.textContent)

const globeArcs = () =>
  within(screen.getByRole('list', { name: 'Globe arcs' }))
    .queryAllByRole('listitem')
    .map((li) => li.textContent)

describe('Connections page', () => {
  it('picks two airports and lists the paths, shortest first', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/connections')
    expect(screen.getByText('Pick two airports to see the ways between them.')).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('not bookable flights')

    await user.type(screen.getByLabelText('From'), 'TLV')
    await user.click(within(await screen.findByRole('list', { name: 'Matching airports' })).getByRole('button', { name: /TLV/ }))
    await user.type(screen.getByLabelText('To'), 'JFK')
    await user.click(within(await screen.findByRole('list', { name: 'Matching airports' })).getByRole('button', { name: /JFK/ }))

    await screen.findByRole('list', { name: 'Itineraries' })
    // Default max_stops=1: the spec's 5 itineraries.
    expect(paths()).toEqual(['TLV → JFK', 'TLV → LHR → JFK', 'TLV → FRA → JFK', 'TLV → IST → JFK', 'TLV → DXB → JFK'])
    expect(screen.getByText(/5 paths · direct 9,137 km/)).toBeInTheDocument()
  })

  it('selects a path, draws its legs on the globe and keeps it in the URL', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/connections?from=TLV&to=JFK')
    await screen.findByRole('list', { name: 'Itineraries' })
    // The first path is selected by default.
    await waitFor(() => expect(globeArcs()).toEqual(['0-LLBG-KJFK']))

    await user.click(screen.getByRole('button', { name: /TLV → FRA → JFK/ }))
    expect(screen.getByRole('button', { name: /TLV → FRA → JFK/ })).toHaveAttribute('aria-pressed', 'true')
    await waitFor(() => expect(globeArcs()).toEqual(['0-LLBG-EDDF', '1-EDDF-KJFK']))
    expect(screen.getByRole('button', { name: /TLV → FRA → JFK/ })).toHaveTextContent('9,162 km · detour ×1.003')

    // The TLV→FRA leg lists El Al (codeshare) before Lufthansa.
    const legs = screen.getByRole('list', { name: 'Legs of TLV-FRA-JFK' })
    const first = within(legs).getAllByRole('listitem')[0]
    expect(first).toHaveTextContent('TLV → FRA')
    expect(first).toHaveTextContent('El Al Israel Airlines' + 'codeshare' + 'Lufthansa')
  })

  it('reads stops and same airline from the URL and changes them', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/connections?from=TLV&to=JFK&max_stops=2&same_airline=true&path=TLV-FRA-IST-JFK')
    await screen.findByRole('list', { name: 'Itineraries' })
    expect(paths()).toEqual(['TLV → JFK', 'TLV → LHR → JFK', 'TLV → FRA → JFK', 'TLV → FRA → IST → JFK', 'TLV → DXB → JFK'])
    expect(screen.getByRole('button', { name: /TLV → FRA → IST → JFK/ })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('list', { name: 'Legs of TLV-FRA-IST-JFK' })).toHaveTextContent('1 stop en route')
    expect(screen.getByRole('checkbox', { name: 'Same airline' })).toBeChecked()
    expect(screen.getByRole('button', { name: '2 stops', pressed: true })).toBeInTheDocument()

    await user.click(screen.getByRole('checkbox', { name: 'Same airline' }))
    await waitFor(() => expect(paths()).toHaveLength(8))
    await user.click(screen.getByRole('button', { name: 'Direct' }))
    await waitFor(() => expect(paths()).toEqual(['TLV → JFK']))
    expect(within(screen.getByRole('list', { name: 'Legs of TLV-JFK' })).getByRole('link', { name: 'El Al Israel Airlines' })).toHaveAttribute(
      'href',
      '/airlines/1',
    )
  })

  it('swaps origin and destination', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/connections?from=TLV&to=JFK&max_stops=0')
    await screen.findByRole('list', { name: 'Itineraries' })
    await user.click(screen.getByRole('button', { name: 'Swap' }))
    await waitFor(() => expect(paths()).toEqual(['JFK → TLV']))
  })

  it('says when there is no path', async () => {
    renderWithProviders(<App />, '/connections?from=LLHZ&to=JFK')
    expect(await screen.findByText('No paths from LLHZ to JFK with up to 1 stop.')).toBeInTheDocument()
  })

  it('shows the problem detail for a 400 and a 404', async () => {
    const { unmount } = renderWithProviders(<App />, '/connections?from=TLV&to=LLBG')
    expect(await screen.findByRole('alert')).toHaveTextContent('different airports')
    unmount()
    renderWithProviders(<App />, '/connections?from=XXX&to=JFK')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Not found')
    expect(alert).toHaveTextContent('XXX')
  })
})
