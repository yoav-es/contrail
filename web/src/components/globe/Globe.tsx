import { lazy, Suspense, useMemo } from 'react'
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
 * A globe that fills its container, or a notice when this browser has no
 * WebGL. In that case the globe chunk is not even downloaded.
 */
export function Globe({ className, maxArcs = MAX_ARCS, data, ...props }: Props) {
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
