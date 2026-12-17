import { lazy, Suspense } from 'react'
import { useElementSize } from '../../lib/useElementSize'
import { hasWebGL } from '../../lib/webgl'
import styles from '../globe/Globe.module.css'
import type { LiveGlobeViewProps } from './LiveGlobeView'

// Same pattern as globe/Globe.tsx: check WebGL first, measure the
// container, and load three.js only when the globe is actually shown.
const LiveGlobeView = lazy(() => import('./LiveGlobeView'))

type Props = Omit<LiveGlobeViewProps, 'width' | 'height'> & { className?: string }

/** The live globe, or the usual notice when this browser has no WebGL. */
export function LiveGlobe({ className, ...props }: Props) {
  const [ref, size] = useElementSize<HTMLDivElement>()
  if (!hasWebGL()) {
    return (
      <div className={`${styles.frame} ${styles.off} ${className ?? ''}`} role="note">
        <p>
          The 3D globe needs WebGL, which this browser has turned off or doesn't support (often because hardware
          acceleration is disabled). The status, table and charts below still work.
        </p>
      </div>
    )
  }
  return (
    <div ref={ref} className={`${styles.frame} ${className ?? ''}`}>
      <Suspense fallback={<p className={styles.loading}>Loading globe…</p>}>
        <LiveGlobeView {...props} width={size.width} height={size.height} />
      </Suspense>
    </div>
  )
}
