import { setGlobeEnabled, useGlobeEnabled } from '../lib/globePreference'
import { hasWebGL } from '../lib/webgl'

/** Header switch: run the app with or without the 3D globe. */
export function GlobeToggle() {
  const enabled = useGlobeEnabled()
  if (!hasWebGL()) return <span className="muted globe-toggle">Globe unavailable (no WebGL)</span>
  return (
    <button
      type="button"
      className="toggle-switch globe-toggle"
      aria-pressed={enabled}
      onClick={() => setGlobeEnabled(!enabled)}
    >
      Globe {enabled ? 'on' : 'off'}
    </button>
  )
}
