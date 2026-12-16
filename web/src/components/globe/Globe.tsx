import { lazy, Suspense, useMemo } from 'react'
import { setGlobeEnabled, useGlobeEnabled } from '../../lib/globePreference'
import { useElementSize } from '../../lib/useElementSize'
import { hasWebGL } from '../../lib/webgl'
import { capArcs, MAX_ARCS } from './arcs'
import type { GlobeViewProps } from './GlobeView'
import styles from './Globe.module.css'

// React.lazy + dynamic import(): Vite puts GlobeView (and three.js with it)
// in a separate chunk that the browser downloads only when a globe is first
// shown. Suspense renders the fallback until that chunk has arrived.
const GlobeView = lazy(() => import('./GlobeView'))

type Props = Omit<GlobeViewProps, 'width' | 'height'> & { className?: string; maxArcs?: number }

/**
 * A globe that fills its container, or a notice when it can't or shouldn't
 * be drawn: no WebGL in this browser, or the user switched it off. The
 * chunk is not even downloaded in those cases.
 */
export function Globe({ className, maxArcs = MAX_ARCS, data, ...props }: Props) {
  const enabled = useGlobeEnabled()
  const webgl = hasWebGL()
  const [ref, size] = useElementSize<HTMLDivElement>()
  const capped = useMemo(() => capArcs(data, maxArcs), [data, maxArcs])

  if (!webgl) {
    return (
      <div className={`${styles.frame} ${styles.off} ${className ?? ''}`} role="note">
        <p>
          The 3D globe needs WebGL, which this browser has turned off or doesn't support (often because hardware
          acceleration is disabled). Everything else on this page still works.
        </p>
      </div>
    )
  }
  if (!enabled) {
    return (
      <div className={`${styles.frame} ${styles.off} ${className ?? ''}`} role="note">
        <p>The globe is off.</p>
        <button type="button" className="button" onClick={() => setGlobeEnabled(true)}>
          Turn globe on
        </button>
      </div>
    )
  }

  return (
    <div ref={ref} className={`${styles.frame} ${className ?? ''}`}>
      <Suspense fallback={<p className={styles.loading}>Loading globe…</p>}>
        <GlobeView {...props} data={capped} width={size.width} height={size.height} />
      </Suspense>
      {capped.totalArcs > capped.arcs.length && (
        <p className={styles.caption}>
          Showing the {capped.arcs.length} busiest of {capped.totalArcs} routes
        </p>
      )}
    </div>
  )
}
