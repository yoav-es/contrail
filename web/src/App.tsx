import { Route, Routes } from 'react-router'
import { Layout } from './components/Layout'
import { AirlinePage } from './pages/AirlinePage'
import { AirlinesPage } from './pages/AirlinesPage'
import { AirportPage } from './pages/AirportPage'
import { ExplorePage } from './pages/ExplorePage'
import { NotFoundPage } from './pages/NotFoundPage'

// The URL-to-page table, like a Go ServeMux: each <Route> maps a path
// pattern to a component, and `:code` / `:id` become useParams() values.
export default function App() {
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route index element={<ExplorePage />} />
        <Route path="airports/:code" element={<AirportPage />} />
        <Route path="airlines" element={<AirlinesPage />} />
        <Route path="airlines/:id" element={<AirlinePage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}
