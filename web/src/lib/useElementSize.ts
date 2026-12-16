import { useEffect, useState } from 'react'

/**
 * Tracks an element's size. Returns a callback ref to put on the element,
 * and its current width and height.
 *
 * It is a callback ref (state), not useRef, on purpose: if the element
 * unmounts and a new one mounts later, storing it in state makes the
 * effect run again, so the new element is observed. With useRef the effect
 * would keep watching the first, detached element (this caused a 0x0 globe
 * bug in M3).
 */
export function useElementSize<T extends HTMLElement>() {
  const [el, setEl] = useState<T | null>(null)
  const [size, setSize] = useState({ width: 0, height: 0 })

  useEffect(() => {
    if (!el) return
    const measure = () => setSize({ width: el.clientWidth, height: el.clientHeight })
    measure()
    if (typeof ResizeObserver === 'undefined') return // jsdom in tests
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [el])

  return [setEl, size] as const
}
