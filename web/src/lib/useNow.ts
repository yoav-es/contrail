import { useEffect, useState } from 'react'

/**
 * The current time (epoch ms), re-rendering the component every
 * `intervalMs`. Use it in small leaf components ("Updated 12 s ago"), so
 * only they re-render each second, not the whole page.
 */
export function useNow(intervalMs = 1000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(id)
  }, [intervalMs])
  return now
}
