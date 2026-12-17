import { lazy, Suspense } from 'react'
import { Route, Routes } from 'react-router'
import { Layout } from './components/Layout'
import { Loading } from './components/States'
import { AirlinePage } from './pages/AirlinePage'
import { AirlinesPage } from './pages/AirlinesPage'
import { AirportPage } from './pages/AirportPage'
import { ConnectionsPage } from './pages/ConnectionsPage'
import { ExplorePage } from './pages/ExplorePage'
import { NotFoundPage } from './pages/NotFoundPage'

// The stats page is the only user of Recharts, so it is a lazy chunk too:
// the first page load doesn't pay for the chart library.
const StatsPage = lazy(() => import('./pages/StatsPage').then((m) => ({ default: m.StatsPage })))
// The Live page uses Recharts as well (and its own globe chunk).
const LivePage = lazy(() => import('./pages/LivePage').then((m) => ({ default: m.LivePage })))

// The URL-to-page table, like a Go ServeMux: each <Route> maps a path
// pattern to a component, and `:code` / `:id` become useParams() values.
export default function App() {
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route index element={<ExplorePage />} />
        <Route path="airports/:code" element={<AirportPage />} />
        <Route path="connections" element={<ConnectionsPage />} />
        <Route path="airlines" element={<AirlinesPage />} />
        <Route path="airlines/:id" element={<AirlinePage />} />
        <Route
          path="stats"
          element={
            <Suspense fallback={<Loading label="Loading charts…" />}>
              <StatsPage />
            </Suspense>
          }
        />
        <Route
          path="live"
          element={
            <Suspense fallback={<Loading label="Loading the live page…" />}>
              <LivePage />
            </Suspense>
          }
        />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}
