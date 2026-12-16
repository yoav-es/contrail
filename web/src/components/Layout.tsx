import { NavLink, Outlet } from 'react-router'
import { GlobeToggle } from './GlobeToggle'

/** The frame around every page: header with navigation, content, footer. */
export function Layout() {
  return (
    <div className="app">
      <header className="app-header">
        <NavLink to="/" className="brand" end>
          <span aria-hidden="true" className="brand-mark" />
          Contrail
        </NavLink>
        <nav aria-label="Main">
          <NavLink to="/" end>
            Explore
          </NavLink>
          <NavLink to="/airlines">Airlines</NavLink>
        </nav>
        <GlobeToggle />
      </header>
      <main className="app-main">
        <Outlet />
      </main>
      <Footer />
    </div>
  )
}

export function Footer() {
  return (
    <footer className="app-footer">
      Airport data:{' '}
      <a href="https://ourairports.com/data/" target="_blank" rel="noreferrer">
        OurAirports
      </a>{' '}
      (public domain). Airline and route data:{' '}
      <a href="https://openflights.org/data" target="_blank" rel="noreferrer">
        OpenFlights
      </a>{' '}
      (ODbL); routes are historical (~2014).
    </footer>
  )
}
