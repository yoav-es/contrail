import { useEffect, useState } from 'react'
import { api } from './api/client'

type Status = 'checking' | 'ready' | 'unavailable'

// Placeholder: proves the browser -> nginx -> Go API -> PostGIS path works.
export default function App() {
  const [status, setStatus] = useState<Status>('checking')

  useEffect(() => {
    const controller = new AbortController()
    api
      .GET('/readyz', { signal: controller.signal })
      .then(({ response }) => setStatus(response.ok ? 'ready' : 'unavailable'))
      .catch((err: unknown) => {
        if (!(err instanceof DOMException && err.name === 'AbortError')) {
          setStatus('unavailable')
        }
      })
    return () => controller.abort()
  }, [])

  return (
    <main className="shell">
      <h1>Contrail</h1>
      <p>Flight routes on a globe. Under construction.</p>
      <p className={`status status-${status}`}>API: {status}</p>
    </main>
  )
}
