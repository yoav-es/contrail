import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import Globe, { type GlobeMethods } from 'react-globe.gl'
import {
  BufferAttribute,
  BufferGeometry,
  Color,
  DoubleSide,
  InstancedMesh,
  Matrix4,
  MeshBasicMaterial,
  MeshPhongMaterial,
  Object3D,
  Raycaster,
  Vector2,
  Vector3,
} from 'three'
import countries from 'world-atlas/countries-110m.json'
import type { LiveAircraft, LiveTrackPoint } from '../../api/client'
import { drawEarthTexture } from '../globe/earthTexture'
import { areaRing, type Area } from '../../live/area'
import { altitudeBand, bandColour, extrapolate, extrapolationCap, SELECTED_COLOUR, type LatLon } from '../../live/geo'

// Like globe/GlobeView.tsx, this is the only Live module that imports
// react-globe.gl and three.js; LiveGlobe.tsx loads it with React.lazy.
//
// The aircraft are NOT react-globe.gl objects (one mesh each would be
// thousands of draw calls). They are one THREE.InstancedMesh: one shared
// plane-shaped geometry, drawn N times in a single draw call, each copy
// ("instance") with its own 4x4 matrix (position, rotation, size) and
// colour. Moving the planes only rewrites that matrix buffer.

const earthTexture = drawEarthTexture(countries)
const plainMaterial = new MeshPhongMaterial({ color: '#0d1a30', shininess: 4 })
const rendererConfig = { antialias: false, alpha: true, powerPreference: 'low-power' as const }
const MAX_PIXEL_RATIO = 1.5

/** Globe radius in scene units (react-globe.gl's fixed value). */
const GLOBE_RADIUS = 100
/** Height above the surface, as a fraction of the radius. */
const PLANE_ALTITUDE = 0.006
/** Plane length in scene units: ~1° on the globe, readable at the default zoom. */
const PLANE_SIZE = 1.6
const SELECTED_SCALE = 1.7
const AREA_COLOUR = '#7dd3fc'
/** At most 10 matrix rewrites a second. */
const FRAME_MS = 100

/**
 * The silhouette, flat in the XY plane with the nose along +Y and the
 * normal along +Z: fuselage, wings and tail, three triangles.
 */
function planeGeometry(): BufferGeometry {
  // prettier-ignore
  const vertices = new Float32Array([
    0, 0.5, 0,  -0.06, -0.45, 0,  0.06, -0.45, 0, // fuselage
    0, 0.18, 0,  -0.5, -0.12, 0,  0.5, -0.12, 0, // wings
    0, -0.25, 0,  -0.2, -0.48, 0,  0.2, -0.48, 0, // tail
  ])
  const g = new BufferGeometry()
  g.setAttribute('position', new BufferAttribute(vertices, 3))
  g.computeVertexNormals()
  return g
}

const geometry = planeGeometry()
// MeshBasicMaterial ignores lights, so a plane keeps its band colour on the
// night side too. The per-instance colour multiplies this white.
const material = new MeshBasicMaterial({ color: '#ffffff', side: DoubleSide })

export interface LiveGlobeViewProps {
  aircraft: readonly LiveAircraft[]
  selected: string | null
  track: readonly LiveTrackPoint[] | null
  /** Median gap between snapshots (s), for the extrapolation cap. */
  gapS: number
  /** Browser clock minus server clock (ms). */
  clockOffsetMs: number
  onSelect: (icao24: string) => void
  /** The area shown (a ring on the globe), or null for the world. */
  area: Area | null
  /** A click on the Earth, not on a plane: the new area centre. */
  onPickPoint: (p: LatLon) => void
  width: number
  height: number
}

// Scratch objects reused every frame, so the animation loop allocates
// nothing (garbage collection pauses show up as stutter).
const _m = new Matrix4()
const _up = new Vector3()
const _east = new Vector3()
const _north = new Vector3()
const _fwd = new Vector3()
const _right = new Vector3()
const _pos = new Vector3()
const _scale = new Vector3()
const _colour = new Color()
const POLE = new Vector3(0, 1, 0) // react-globe.gl's north pole is +Y

export default function LiveGlobeView(props: LiveGlobeViewProps) {
  const { aircraft, selected, track, gapS, clockOffsetMs, onSelect, area, onPickPoint, width, height } = props
  const globe = useRef<GlobeMethods | undefined>(undefined)
  const mesh = useRef<InstancedMesh | null>(null)
  const [ready, setReady] = useState(false)

  // The animation loop reads the latest props through this ref, so it can
  // keep running instead of restarting on every render.
  const latest = useRef({ aircraft, selected, gapS, clockOffsetMs })
  useEffect(() => {
    latest.current = { aircraft, selected, gapS, clockOffsetMs }
  })

  useEffect(() => {
    globe.current?.renderer().setPixelRatio(Math.min(window.devicePixelRatio || 1, MAX_PIXEL_RATIO))
  }, [ready])

  /** Rewrites every instance matrix for the time now. */
  const place = useCallback(() => {
    const g = globe.current
    const m = mesh.current
    if (!g || !m) return
    const { aircraft, selected, gapS, clockOffsetMs } = latest.current
    const serverNow = Date.now() - clockOffsetMs
    const cap = extrapolationCap(gapS)
    m.count = Math.min(aircraft.length, m.instanceMatrix.count)
    for (let i = 0; i < m.count; i++) {
      const a = aircraft[i]
      const { lat, lon } = extrapolate(a, serverNow, cap)
      const c = g.getCoords(lat, lon, PLANE_ALTITUDE)
      _pos.set(c.x, c.y, c.z)
      // A local frame at the plane: up (away from the centre), east and
      // north (tangent to the sphere). Near a pole east is undefined, so
      // fall back to any tangent direction.
      _up.copy(_pos).normalize()
      _east.crossVectors(POLE, _up)
      if (_east.lengthSq() < 1e-8) _east.set(1, 0, 0)
      _east.normalize()
      _north.crossVectors(_up, _east)
      // Heading is clockwise from north: forward = north·cos h + east·sin h.
      const h = ((a.heading_deg ?? 0) * Math.PI) / 180
      _fwd.copy(_north).multiplyScalar(Math.cos(h)).addScaledVector(_east, Math.sin(h))
      _right.crossVectors(_fwd, _up) // to the plane's right, still tangent
      const s = PLANE_SIZE * (a.icao24 === selected ? SELECTED_SCALE : 1)
      _m.makeBasis(_right, _fwd, _up)
      _m.scale(_scale.set(s, s, s))
      _m.setPosition(_pos)
      m.setMatrixAt(i, _m)
    }
    m.instanceMatrix.needsUpdate = true
    m.boundingSphere = null // the planes moved: the raycaster recomputes it
  }, [])

  // (Re)build the mesh when the globe is ready or the fleet outgrows it.
  const capacity = nextCapacity(aircraft.length)
  useEffect(() => {
    const g = globe.current
    if (!ready || !g) return
    const m = new InstancedMesh(geometry, material, capacity)
    m.frustumCulled = false // instances move; the default culling box is the geometry's
    m.count = 0
    // Parent the planes to the globe object, not the scene root: the globe's
    // intro animation spins and scales that object, and the planes must turn
    // with it (as Explore's arcs and points, which live inside it, do).
    const parent = globeObject(g)
    parent.add(m)
    mesh.current = m
    return () => {
      parent.remove(m)
      m.dispose()
      mesh.current = null
    }
  }, [ready, capacity])

  // Colours change only with a new snapshot or a new selection.
  useEffect(() => {
    const m = mesh.current
    if (!m) return
    const n = Math.min(aircraft.length, m.instanceMatrix.count)
    for (let i = 0; i < n; i++) {
      const a = aircraft[i]
      m.setColorAt(i, _colour.set(a.icao24 === selected ? SELECTED_COLOUR : bandColour[altitudeBand(a)]))
    }
    if (m.instanceColor) m.instanceColor.needsUpdate = true
    place() // a new snapshot snaps every plane to its fresh fix at once
  }, [aircraft, selected, capacity, ready, place])

  // The animation loop: requestAnimationFrame runs before each screen
  // refresh (60+ times a second); we only do work every FRAME_MS.
  useEffect(() => {
    if (!ready) return
    let frame = 0
    let last = 0
    const tick = (t: number) => {
      if (t - last >= FRAME_MS) {
        last = t
        place()
      }
      frame = requestAnimationFrame(tick)
    }
    frame = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(frame)
  }, [ready, place])

  // Picking: a click (not a drag) casts a ray from the camera through the
  // mouse; InstancedMesh.raycast reports which instance it hit.
  useEffect(() => {
    const g = globe.current
    if (!ready || !g) return
    const canvas = g.renderer().domElement
    const raycaster = new Raycaster()
    const ndc = new Vector2()
    let down: { x: number; y: number } | null = null
    const onDown = (e: PointerEvent) => {
      down = { x: e.clientX, y: e.clientY }
    }
    const onUp = (e: PointerEvent) => {
      if (!down || Math.hypot(e.clientX - down.x, e.clientY - down.y) > 5) return // a drag rotates the globe
      const m = mesh.current
      if (!m) return
      const rect = canvas.getBoundingClientRect()
      ndc.set(((e.clientX - rect.left) / rect.width) * 2 - 1, -((e.clientY - rect.top) / rect.height) * 2 + 1)
      raycaster.setFromCamera(ndc, g.camera())
      // Planes on the far side are hidden by the Earth: ignore hits behind it.
      const earth = raycaster.ray.distanceSqToPoint(new Vector3()) < GLOBE_RADIUS ** 2
      const earthDistance = earth ? sphereHitDistance(raycaster) : Infinity
      const hit = raycaster.intersectObject(m, false).find((h) => h.distance <= earthDistance + 1)
      const a = hit?.instanceId !== undefined ? latest.current.aircraft[hit.instanceId] : undefined
      if (a) {
        onSelect(a.icao24)
        return
      }
      // A click on the Earth itself (not space, not a plane) moves the area.
      // toGlobeCoords accounts for the globe's own rotation and scale.
      const c = g.toGlobeCoords(e.clientX - rect.left, e.clientY - rect.top)
      if (c) onPickPoint({ lat: c.lat, lon: c.lng })
    }
    canvas.addEventListener('pointerdown', onDown)
    canvas.addEventListener('pointerup', onUp)
    return () => {
      canvas.removeEventListener('pointerdown', onDown)
      canvas.removeEventListener('pointerup', onUp)
    }
  }, [ready, onSelect, onPickPoint])

  // Turn the globe to a new area's centre, keeping the zoom.
  const centreLat = area?.lat
  const centreLon = area?.lon
  useEffect(() => {
    const g = globe.current
    if (!ready || !g || centreLat === undefined || centreLon === undefined) return
    g.pointOfView({ lat: centreLat, lng: centreLon, altitude: g.pointOfView().altitude }, 800)
  }, [ready, centreLat, centreLon])

  // Paths react-globe.gl draws: the selected aircraft's track and the area's ring.
  const paths = useMemo(() => {
    const out: GlobePath[] = []
    if (track && track.length > 1) out.push({ id: 'track', points: track.map((p) => p.location) })
    if (area) out.push({ id: 'area', points: areaRing(area) })
    return out
  }, [track, area])

  return (
    <Globe
      ref={globe}
      width={width}
      height={height}
      onGlobeReady={() => setReady(true)}
      rendererConfig={rendererConfig}
      backgroundColor="rgba(0,0,0,0)"
      globeImageUrl={earthTexture}
      globeMaterial={earthTexture ? undefined : plainMaterial}
      showGraticules
      atmosphereColor="#4f7fd1"
      atmosphereAltitude={0.15}
      pathsData={paths}
      pathPoints="points"
      pathPointLat={(p: LatLon) => p.lat}
      pathPointLng={(p: LatLon) => p.lon}
      pathPointAlt={PLANE_ALTITUDE / 2}
      pathColor={(p: object) => ((p as GlobePath).id === 'area' ? AREA_COLOUR : SELECTED_COLOUR)}
      pathStroke={(p: object) => ((p as GlobePath).id === 'area' ? 0.25 : 0.35)}
      pathTransitionDuration={0}
    />
  )
}

/**
 * The three-globe object inside the scene (it carries getCoords). globe.gl
 * doesn't expose it, so find it by that method; fall back to the scene.
 */
function globeObject(g: GlobeMethods): Object3D {
  const scene = g.scene()
  return scene.children.find((o) => typeof (o as { getCoords?: unknown }).getCoords === 'function') ?? scene
}

interface GlobePath {
  id: 'track' | 'area'
  points: LatLon[]
}

/** Instance capacity in steps (256, 512, 1024, …), so the mesh is rebuilt rarely. */
function nextCapacity(n: number): number {
  let c = 256
  while (c < n) c *= 2
  return c
}

/** Distance along the ray to the Earth sphere (the ray is known to hit it). */
function sphereHitDistance(raycaster: Raycaster): number {
  const { origin, direction } = raycaster.ray
  const b = origin.dot(direction)
  const c = origin.lengthSq() - GLOBE_RADIUS ** 2
  return -b - Math.sqrt(Math.max(0, b * b - c))
}
