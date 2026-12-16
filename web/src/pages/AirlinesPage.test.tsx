import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { failingFetch, renderWithProviders } from '../test/render'
import { AirlinesPage } from './AirlinesPage'

const names = (table: HTMLElement) =>
  within(table)
    .getAllByRole('row')
    .slice(1)
    .map((row) => within(row).getAllByRole('cell')[0].textContent)

describe('Airlines page', () => {
  it('pages through airlines with "Load more"', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AirlinesPage pageSize={4} />)
    const table = await screen.findByRole('table', { name: 'Airlines' })
    expect(names(table)).toEqual(['El Al Israel Airlines', 'British Airways', 'Lufthansa', 'Emirates'])

    await user.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => expect(names(table)).toHaveLength(6))
    expect(names(table).slice(4)).toEqual(['Unknown Charter', "Sun d'Or International Airlines"])
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
    expect(screen.getByText('6 shown')).toBeInTheDocument()
  })

  it('filters by status', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AirlinesPage />)
    await screen.findByRole('table', { name: 'Airlines' })
    await user.selectOptions(screen.getByLabelText('Status'), 'inactive')
    await waitFor(() => expect(names(screen.getByRole('table'))).toEqual(["Sun d'Or International Airlines"]))
  })

  it('filters by country, using the countries list', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AirlinesPage />)
    await screen.findByRole('option', { name: 'Israel' })
    await user.selectOptions(screen.getByLabelText('Country'), 'IL')
    await waitFor(() =>
      expect(names(screen.getByRole('table'))).toEqual(['El Al Israel Airlines', "Sun d'Or International Airlines"]),
    )
  })

  it('searches by code, exact matches first', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AirlinesPage />)
    await screen.findByRole('table', { name: 'Airlines' })
    await user.type(screen.getByLabelText('Search'), 'ly')
    await waitFor(() => expect(names(screen.getByRole('table'))[0]).toBe('El Al Israel Airlines'))
    expect(screen.getByRole('link', { name: 'El Al Israel Airlines' })).toHaveAttribute('href', '/airlines/1')
  })

  it('shows an empty state when nothing matches', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AirlinesPage />)
    await screen.findByRole('table', { name: 'Airlines' })
    await user.type(screen.getByLabelText('Search'), 'no such airline')
    expect(await screen.findByText('No airlines match these filters.')).toBeInTheDocument()
  })

  it('shows the problem detail on a 400', async () => {
    vi.stubGlobal('fetch', failingFetch(400, 'invalid cursor'))
    renderWithProviders(<AirlinesPage />)
    expect(await screen.findByRole('alert')).toHaveTextContent('invalid cursor')
  })
})
