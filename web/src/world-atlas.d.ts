// world-atlas ships plain JSON without types. Declaring the one file we use
// keeps `resolveJsonModule` off (it would type-check a 100 KB literal).
declare module 'world-atlas/countries-110m.json' {
  import type { Topology } from 'topojson-specification'
  const topology: Topology
  export default topology
}
