import { useEffect, useMemo, useRef } from 'react'
import Globe, { type GlobeMethods } from 'react-globe.gl'
import { MeshPhongMaterial } from 'three'
import countries from 'world-atlas/countries-110m.json'
import type { GlobeArc, GlobeData, GlobePoint } from './arcs'
import { drawEarthTexture } from './earthTexture'

// The only module that imports react-globe.gl and three.js. It is loaded
// with React.lazy (see Globe.tsx), so those ~2 MB stay out of the first
// download. Never import it directly.

// Kept light on purpose (the target laptop's GPU is unreliable, and with
// hardware acceleration off the browser renders WebGL in software):
// - one small texture drawn from bundled outlines, no polygon meshes
// - pixel ratio capped at 1.5, no antialiasing, low-power GPU hint
// - no arc animation; at most MAX_ARCS arcs (capped by the caller)
// - renderer created only when this chunk loads (WebGL checked first)
const earthTexture = drawEarthTexture(countries)
const plainMaterial = new MeshPhongMaterial({ color: '#0d1a30', shininess: 4 })
const rendererConfig = { antialias: false, alpha: true, powerPreference: 'low-power' as const }
const MAX_PIXEL_RATIO = 1.5

// Above this many arcs, draw plain lines instead of tubes.
const HEAVY_ARCS = 150

export interface GlobeViewProps {
  data: GlobeData
  width: number
  height: number
  /** Where to turn the camera (e.g. the selected airport). */
  focus?: { lat: number; lng: number } | null
  onPointClick?: (point: GlobePoint) => void
}

export default function GlobeView({ data, width, height, focus, onPointClick }: GlobeViewProps) {
  const globe = useRef<GlobeMethods | undefined>(undefined)
  const heavy = data.arcs.length > HEAVY_ARCS

  useEffect(() => {
    globe.current?.renderer().setPixelRatio(Math.min(window.devicePixelRatio || 1, MAX_PIXEL_RATIO))
  }, [])

  useEffect(() => {
    if (focus) globe.current?.pointOfView({ lat: focus.lat, lng: focus.lng, altitude: 2.2 }, 900)
  }, [focus])

  const arcStroke = useMemo(
    () => (heavy ? null : (arc: object) => 0.25 + 0.12 * Math.min((arc as GlobeArc).weight, 5)),
    [heavy],
  )

  return (
    <Globe
      ref={globe}
      width={width}
      height={height}
      rendererConfig={rendererConfig}
      backgroundColor="rgba(0,0,0,0)"
      globeImageUrl={earthTexture}
      globeMaterial={earthTexture ? undefined : plainMaterial}
      showGraticules
      atmosphereColor="#4f7fd1"
      atmosphereAltitude={0.15}
      arcsData={data.arcs}
      arcStartLat="startLat"
      arcStartLng="startLng"
      arcEndLat="endLat"
      arcEndLng="endLng"
      arcLabel="label"
      arcColor={() => ['rgba(244, 184, 96, 0.95)', 'rgba(94, 234, 212, 0.85)']}
      arcStroke={arcStroke}
      arcAltitudeAutoScale={0.45}
      arcCurveResolution={heavy ? 20 : 48}
      arcCircularResolution={4}
      arcsTransitionDuration={0}
      pointsData={data.points}
      pointLat="lat"
      pointLng="lng"
      pointLabel="label"
      pointColor={(p: object) => ((p as GlobePoint).role === 'origin' ? '#f4b860' : '#5eead4')}
      pointRadius={(p: object) => (p as GlobePoint).radius ?? ((p as GlobePoint).role === 'origin' ? 0.55 : 0.3)}
      pointAltitude={0.01}
      // Merging points into one mesh is much faster but disables hover/click.
      pointsMerge={data.points.length > 300}
      pointsTransitionDuration={0}
      onPointClick={onPointClick ? (p: object) => onPointClick(p as GlobePoint) : undefined}
    />
  )
}
