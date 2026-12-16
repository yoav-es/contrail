import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import App from '../App'
import { renderWithProviders } from '../test/render'

describe('Airline page', () => {
  it('shows details, stats and the network as deduped arcs', async () => {
    renderWithProviders(<App />, '/airlines/1')
    expect(await screen.findByRole('heading', { name: 'El Al Israel Airlines' })).toBeInTheDocument()
    const stats = screen.getByRole('region', { name: 'Statistics' })
    expect(stats).toHaveTextContent('10Routes')
    expect(stats).toHaveTextContent('7Airports')
    expect(stats).toHaveTextContent('6Countries')

    // 10 route rows, 6 airport pairs (TLV with LHR, JFK, CDG, ETM, FRA, IST).
    expect(await screen.findByText('10 routes drawn as 6 arcs (one per airport pair).')).toBeInTheDocument()
    const arcs = await screen.findByRole('list', { name: 'Globe arcs' })
    expect(within(arcs).getAllByRole('listitem')).toHaveLength(6)
  })

  it('sorts the routes table', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/airlines/3')
    const table = await screen.findByRole('table', { name: 'Routes' })
    await user.click(within(table).getByRole('button', { name: /Stops/ })) // numbers: descending first
    const first = within(table).getAllByRole('row')[1]
    expect(first).toHaveTextContent('IST')
    expect(first).toHaveTextContent('JFK')
  })

  it('handles an airline without country or codes', async () => {
    renderWithProviders(<App />, '/airlines/6')
    expect(await screen.findByRole('heading', { name: 'Unknown Charter' })).toBeInTheDocument()
    expect(screen.getByText('No codes or country on record')).toBeInTheDocument()
  })

  it('shows an empty state for an airline without routes', async () => {
    renderWithProviders(<App />, '/airlines/5')
    expect(await screen.findByText('This airline has no routes in the dataset.')).toBeInTheDocument()
  })

  it('rejects a non-numeric id without calling the API', async () => {
    renderWithProviders(<App />, '/airlines/abc')
    expect(await screen.findByRole('alert')).toHaveTextContent('"abc" is not a valid airline id.')
  })

  it('shows the 404 detail for an unknown airline', async () => {
    renderWithProviders(<App />, '/airlines/999')
    expect(await screen.findByRole('alert')).toHaveTextContent('airline 999 not found')
  })
})
