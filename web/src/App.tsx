import { useEffect, useState } from 'react'

type Status = 'checking' | 'ready' | 'unavailable'

// M0 placeholder: proves the browser -> nginx -> Go API -> PostGIS path works.
export default function App() {
  const [status, setStatus] = useState<Status>('checking')

  useEffect(() => {
    const controller = new AbortController()
    fetch('/api/v1/readyz', { signal: controller.signal })
      .then((res) => setStatus(res.ok ? 'ready' : 'unavailable'))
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
