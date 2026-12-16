import type { Topology } from 'topojson-specification'
import { feature } from 'topojson-client'

// The Earth texture: a small (1024x512) equirectangular image drawn at
// runtime from the bundled Natural Earth outlines (world-atlas). No image
// download, no CDN, and the globe is one textured sphere instead of
// hundreds of polygon meshes, which is cheap even for software WebGL.
export function drawEarthTexture(topology: Topology, width = 1024, height = 512): string | null {
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) return null

  ctx.fillStyle = '#0d1a30' // ocean
  ctx.fillRect(0, 0, width, height)

  const x = (lon: number) => ((lon + 180) / 360) * width
  const y = (lat: number) => ((90 - lat) / 180) * height
  const fc = feature(topology, topology.objects.countries)
  const features = 'features' in fc ? fc.features : [fc]

  ctx.beginPath()
  for (const f of features) {
    const g = f.geometry
    if (!g) continue
    const polygons = g.type === 'Polygon' ? [g.coordinates] : g.type === 'MultiPolygon' ? g.coordinates : []
    for (const polygon of polygons) {
      for (const ring of polygon) {
        // Rings that cross the antimeridian (Russia, Fiji) would draw a
        // band across the whole map: make their longitudes continuous and
        // draw them shifted left and right too; the canvas clips the rest.
        const unwrapped = unwrap(ring)
        for (const shift of unwrapped === ring ? [0] : [-360, 0, 360]) {
          unwrapped.forEach(([lon, lat], i) =>
            i === 0 ? ctx.moveTo(x(lon + shift), y(lat)) : ctx.lineTo(x(lon + shift), y(lat)),
          )
          ctx.closePath()
        }
      }
    }
  }
  ctx.fillStyle = '#1f3152' // land
  ctx.fill('evenodd')
  ctx.strokeStyle = '#3a5582' // borders
  ctx.lineWidth = 0.8
  ctx.stroke()

  return canvas.toDataURL('image/png')
}

/**
 * Returns the ring with longitudes made continuous (no jumps over 180°),
 * or the ring itself if it doesn't cross the antimeridian. Jumps near the
 * poles (Antarctica's edge) are left alone.
 */
export function unwrap(ring: number[][]): number[][] {
  let offset = 0
  let crossed = false
  const out = ring.map(([lon, lat], i) => {
    if (i > 0) {
      const [prevLon, prevLat] = ring[i - 1]
      const jump = lon - prevLon
      if (Math.abs(jump) > 180 && Math.abs(prevLat) < 80) {
        offset -= Math.sign(jump) * 360
        crossed = true
      }
    }
    return [lon + offset, lat]
  })
  return crossed ? out : ring
}
