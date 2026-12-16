import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import App from '../App'
import { renderWithProviders } from '../test/render'

const firstCells = (table: HTMLElement) =>
  within(table)
    .getAllByRole('row')
    .slice(1) // skip the header row
    .map((row) => within(row).getAllByRole('cell')[0].querySelector('.code')?.textContent)

describe('Airport page', () => {
  it('shows details and stats', async () => {
    renderWithProviders(<App />, '/airports/TLV')
    expect(await screen.findByRole('heading', { name: /Ben Gurion International Airport/ })).toBeInTheDocument()
    const stats = screen.getByRole('region', { name: 'Statistics' })
    expect(stats).toHaveTextContent('10Routes out')
    expect(stats).toHaveTextContent('8Routes in')
    expect(stats).toHaveTextContent('7Destinations')
    expect(stats).toHaveTextContent('5Airlines')
  })

  it('lists destinations in API order and sorts by a column', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/airports/TLV')
    const table = await screen.findByRole('table', { name: 'Destinations' })
    expect(firstCells(table)).toEqual(['ETM', 'FRA', 'LHR', 'IST', 'DXB', 'CDG', 'JFK'])

    // Number columns sort descending on the first click, then ascending.
    const distance = within(table).getByRole('button', { name: /Distance/ })
    await user.click(distance)
    expect(within(table).getByRole('columnheader', { name: /Distance/ })).toHaveAttribute('aria-sort', 'descending')
    expect(firstCells(table)).toEqual(['JFK', 'LHR', 'CDG', 'FRA', 'DXB', 'IST', 'ETM'])

    await user.click(distance)
    expect(within(table).getByRole('columnheader', { name: /Distance/ })).toHaveAttribute('aria-sort', 'ascending')
    expect(firstCells(table)).toEqual(['ETM', 'IST', 'DXB', 'FRA', 'CDG', 'LHR', 'JFK'])

    // Text columns start ascending.
    await user.click(within(table).getByRole('button', { name: /Airport/ }))
    expect(firstCells(table)).toEqual(['CDG', 'DXB', 'ETM', 'FRA', 'IST', 'JFK', 'LHR'])
  })

  it('links destinations to airports and airlines', async () => {
    renderWithProviders(<App />, '/airports/TLV')
    const table = await screen.findByRole('table', { name: 'Destinations' })
    expect(within(table).getByRole('link', { name: /Frankfurt am Main Airport/ })).toHaveAttribute('href', '/airports/FRA')
    const fraRow = within(table).getByRole('link', { name: /Frankfurt/ }).closest('tr')!
    expect(within(fraRow).getByRole('link', { name: 'LY' })).toHaveAttribute('href', '/airlines/1')
    expect(within(fraRow).getByTitle('Codeshare')).toBeInTheDocument()
  })

  it('switches to arrivals', async () => {
    const user = userEvent.setup()
    renderWithProviders(<App />, '/airports/IST')
    expect(await screen.findByRole('table', { name: 'Destinations' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Arrivals' }))
    const table = await screen.findByRole('table', { name: 'Origins' })
    expect(screen.getByRole('button', { name: 'Arrivals' })).toHaveAttribute('aria-pressed', 'true')
    expect(firstCells(table)).toEqual(['TLV', 'FRA']) // TLV->IST and FRA->IST, nearest first
  })

  it('shows an empty state when there are no routes', async () => {
    renderWithProviders(<App />, '/airports/LLHZ')
    expect(await screen.findByText('No routes leave this airport.')).toBeInTheDocument()
  })

  it('shows the 404 detail for an unknown airport', async () => {
    renderWithProviders(<App />, '/airports/XYZ')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Not found')
    expect(alert).toHaveTextContent('airport "XYZ" not found')
  })
})
