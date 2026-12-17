import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import App from '../App'
import { failingFetch, renderWithProviders } from '../test/render'

const tableRows = (name: string) => {
  const section = screen.getByRole('region', { name })
  return within(within(section).getByRole('table'))
    .getAllByRole('row')
    .slice(1)
    .map((r) => within(r).getAllByRole('cell').map((c) => c.textContent))
}

describe('Stats page', () => {
  it('is linked from the header nav', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />)
    await user.click(screen.getByRole('link', { name: 'Stats' }))
    // First test in the file: it pays for the cold import of the lazy page
    // chunk, which can take seconds when the machine is busy.
    expect(await screen.findByRole('heading', { level: 1, name: 'Stats' }, { timeout: 10_000 })).toBeInTheDocument()
  })

  it('charts the top airports and switches the ranking', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/stats')
    const name = /Busiest airports/
    await waitFor(() => expect(tableRows('Busiest airports by routes')).toHaveLength(9))
    expect(tableRows('Busiest airports by routes').slice(0, 3)).toEqual([
      ['TLV Ben Gurion International Airport', '10'],
      ['LHR London Heathrow Airport', '5'],
      ['FRA Frankfurt am Main Airport', '4'],
    ])
    // The bars link to the airport pages (via the data table for keyboards).
    const section = screen.getByRole('region', { name })
    expect(within(section).getByRole('link', { name: 'Ben Gurion International Airport' })).toHaveAttribute(
      'href',
      '/airports/TLV',
    )
    // Recharts draws the bars as SVG.
    await waitFor(() => expect(section.querySelectorAll('.recharts-bar-rectangle').length).toBe(9))

    await user.click(within(screen.getByRole('group', { name: 'Rank airports by' })).getByRole('button', { name: 'Destinations' }))
    await waitFor(() =>
      expect(tableRows('Busiest airports by destinations').slice(0, 3).map((r) => r[1])).toEqual(['7', '4', '4']),
    )
    expect(tableRows('Busiest airports by destinations')[1][0]).toContain('FRA')
    expect(screen.getByRole('button', { name: 'Destinations', pressed: true })).toBeInTheDocument()
  })

  it('reads the switches from the URL', async () => {
    renderWithProviders(<App />, '/stats?airports_by=airlines&countries_by=airlines&bucket_km=1000')
    await waitFor(() => expect(tableRows('Top countries by airlines')).toHaveLength(4))
    expect(tableRows('Top countries by airlines')).toEqual([
      ['IL Israel', '2'],
      ['AE United Arab Emirates', '1'],
      ['DE Germany', '1'],
      ['GB United Kingdom', '1'],
    ])
    await waitFor(() => expect(tableRows('Busiest airports by airlines')[0]).toEqual(['TLV Ben Gurion International Airport', '5']))
    await waitFor(() => expect(tableRows('Route distances')[0][0]).toBe('0–1,000 km'))
    expect(tableRows('Route distances')).toHaveLength(12)
  })

  it('shows the distance histogram with its summary', async () => {
    renderWithProviders(<App />, '/stats')
    await waitFor(() => expect(tableRows('Route distances')).toHaveLength(23))
    const summary = screen.getByLabelText('Distance summary')
    expect(summary).toHaveTextContent('28Routes')
    expect(summary).toHaveTextContent('3,425 kmMedian')
    expect(summary).toHaveTextContent('8,374 km90th percentile')
    expect(summary).toHaveTextContent('11,022 kmLongest')
    expect(tableRows('Route distances')[7]).toEqual(['3,500–4,000 km', '5'])
    expect(screen.getByText(/Histogram of 28 routes in 500 km bands/)).toBeInTheDocument()
  })

  it('ranks countries by routes by default', async () => {
    renderWithProviders(<App />, '/stats')
    await waitFor(() => expect(tableRows('Top countries by routes')).toHaveLength(7))
    expect(tableRows('Top countries by routes').map((r) => r[1])).toEqual(['11', '6', '4', '3', '2', '1', '1'])
  })

  it('shows an error per chart when the API fails', async () => {
    vi.stubGlobal('fetch', failingFetch(500, 'database unavailable'))
    renderWithProviders(<App />, '/stats')
    await waitFor(() => expect(screen.getAllByRole('alert')).toHaveLength(3))
    expect(screen.getAllByRole('alert')[0]).toHaveTextContent('database unavailable')
  })

  it('shows empty states when there is no data', async () => {
    vi.stubGlobal('fetch', async (input: Request) => {
      const url = new URL(input.url)
      const body = url.pathname.endsWith('distance-histogram')
        ? { bucket_km: 500, summary: { routes: 0, median_km: null, p90_km: null, max_km: null }, items: [] }
        : { by: 'routes', items: [] }
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })
    })
    renderWithProviders(<App />, '/stats')
    expect(await screen.findByText('No airports have routes in the dataset.')).toBeInTheDocument()
    expect(await screen.findByText('There are no routes in the dataset.')).toBeInTheDocument()
    expect(await screen.findByText('No countries to show.')).toBeInTheDocument()
  })
})
