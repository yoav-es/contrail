import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import App from '../App'
import { failingFetch, renderWithProviders } from '../test/render'

describe('Explore page', () => {
  it('searches airports and shows routes for the selected one', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />)

    await user.type(screen.getByLabelText('Search airports'), 'london')
    const results = await screen.findByRole('list', { name: 'Matching airports' })
    const options = within(results).getAllByRole('button')
    // Both London airports match by city; the spec doesn't fix their order.
    expect(options).toHaveLength(2)
    expect(results).toHaveTextContent('LHR')
    expect(results).toHaveTextContent('LGW')

    await user.click(within(results).getByRole('button', { name: /LHR/ }))
    expect(await screen.findByRole('heading', { name: /London Heathrow Airport/ })).toBeInTheDocument()
    const destinations = await screen.findByRole('list', { name: 'Destinations' })
    expect(within(destinations).getAllByRole('listitem')).toHaveLength(4) // LHR -> TLV, JFK, DXB, CDG
    expect(screen.getByRole('link', { name: 'Airport details' })).toHaveAttribute('href', '/airports/LHR')
  })

  it('draws one arc per destination on the (lazy) globe, with hover labels', async () => {
    renderWithProviders(<App />, '/?airport=TLV')
    const arcs = await screen.findByRole('list', { name: 'Globe arcs' })
    await waitFor(() => expect(within(arcs).getAllByRole('listitem')).toHaveLength(7))
    const etm = within(arcs).getByText('LLBG-LLER')
    expect(etm.dataset.label).toContain('TLV → ETM')
    expect(etm.dataset.label).toContain('El Al Israel Airlines, Unknown Charter')
    expect(screen.getByTestId('globe')).toHaveAttribute('data-points', '8')
  })

  it('shows the network overview when no airport is selected', async () => {
    renderWithProviders(<App />)
    await waitFor(() => expect(screen.getByTestId('globe')).toHaveAttribute('data-points', '9'))
    expect(within(screen.getByRole('list', { name: 'Globe arcs' })).queryAllByRole('listitem')).toHaveLength(0)
    expect(screen.getByText(/The globe shows the 9 busiest airports/)).toBeInTheDocument()
  })

  it('selects an airport by clicking its overview point', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />)
    const tlv = await screen.findByRole('button', { name: 'Point TLV' })
    await user.click(tlv)
    expect(await screen.findByRole('heading', { name: /Ben Gurion International Airport/ })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('globe')).toHaveAttribute('data-points', '8'))
  })

  it('says when a search finds nothing', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />)
    await user.type(screen.getByLabelText('Search airports'), 'zzzz')
    expect(await screen.findByText(/No airports match/)).toBeInTheDocument()
  })

  it('shows an empty state for an airport without routes', async () => {
    renderWithProviders(<App />, '/?airport=LLHZ')
    expect(await screen.findByText('No routes leave this airport in the dataset.')).toBeInTheDocument()
  })

  it('shows the problem detail when the API fails', async () => {
    vi.stubGlobal('fetch', failingFetch(500, 'database unavailable'))
    renderWithProviders(<App />, '/?airport=TLV')
    expect(await screen.findByRole('alert')).toHaveTextContent('database unavailable')
  })

  it('credits the data sources in the footer', () => {
    renderWithProviders(<App />)
    expect(screen.getByRole('link', { name: 'OurAirports' })).toHaveAttribute('href', 'https://ourairports.com/data/')
    expect(screen.getByRole('link', { name: 'OpenFlights' })).toHaveAttribute('href', 'https://openflights.org/data')
    expect(screen.getByRole('contentinfo')).toHaveTextContent('routes are historical (~2014)')
  })
})
