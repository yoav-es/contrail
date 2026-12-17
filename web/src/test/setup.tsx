import '@testing-library/jest-dom/vitest'
import { cleanup, configure } from '@testing-library/react'
import { afterEach, beforeEach, vi } from 'vitest'
import { resetWebGLCache } from '../lib/webgl'
import { createMockFetch } from '../mocks/handlers'

// jsdom has no WebGL, so the real globe can't run in tests. This stand-in
// renders the data it receives as plain HTML, so tests can check what the
// globe would draw (and never touch the GPU).
vi.mock('react-globe.gl', () => ({
  default: (props: {
    arcsData?: { id: string; label: string }[]
    pointsData?: { id: string; code: string }[]
    onPointClick?: (point: object) => void
    width?: number
    height?: number
  }) => (
    <div
      data-testid="globe"
      data-points={props.pointsData?.length ?? 0}
      data-width={props.width ?? 0}
      data-height={props.height ?? 0}
    >
      <ul aria-label="Globe arcs">
        {props.arcsData?.map((arc) => (
          <li key={arc.id} data-label={arc.label}>
            {arc.id}
          </li>
        ))}
      </ul>
      {props.onPointClick && (
        <ul aria-label="Globe points">
          {props.pointsData?.map((p) => (
            <li key={p.id}>
              <button type="button" aria-label={`Point ${p.code}`} onClick={() => props.onPointClick?.(p)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  ),
}))

// findBy*/waitFor give up after 1 s by default. The lazy pages (Stats,
// Live) import their chunk on first render, which can take longer than
// that when the whole suite runs in parallel.
configure({ asyncUtilTimeout: 3000 })

// Every test starts with the fixture-backed fake API. A test can replace it
// with vi.stubGlobal('fetch', ...) to simulate errors.
beforeEach(() => {
  vi.stubGlobal('fetch', createMockFetch())
  // jsdom has no canvas: pretend WebGL exists (the globe itself is mocked
  // above) and that 2D canvas doesn't (so no Earth texture is drawn).
  // Tests for the no-WebGL path override this.
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(((type: string) =>
    type.startsWith('webgl') ? ({} as WebGLRenderingContext) : null) as HTMLCanvasElement['getContext'])
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetWebGLCache()
  localStorage.clear()
})
