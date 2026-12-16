// Load test for the static API (M4). See docs/specs/observability.md.
//
// Run (from the repo root, with the stack up):
//   docker compose --profile observability run --rm k6 run -o opentelemetry /scripts/static.ts
//   ... -e SCENARIO=stress   to find the breaking point
//
// k6 runs TypeScript directly. Each virtual user (VU) loops over `default`:
// pick a request type by weight, send it, check it, think for a second.

import http from 'k6/http'
import type { RefinedResponse, ResponseType } from 'k6/http'
import { check, sleep } from 'k6'
import type { Options } from 'k6/options'

const BASE = __ENV.BASE_URL ?? 'http://api:8080/api/v1'
const SCENARIO = (__ENV.SCENARIO ?? 'baseline') as 'baseline' | 'stress'

const stages: Record<typeof SCENARIO, Options['stages']> = {
  // A steady, realistic load: compare cache on/off and the two engines with it.
  baseline: [
    { duration: '30s', target: 50 },
    { duration: '2m', target: 50 },
    { duration: '15s', target: 0 },
  ],
  // Steps up until something gives. Read the result in Grafana.
  stress: [
    { duration: '30s', target: 50 },
    { duration: '1m', target: 100 },
    { duration: '1m', target: 200 },
    { duration: '1m', target: 300 },
    { duration: '1m', target: 400 },
    { duration: '30s', target: 0 },
  ],
}

// One always-true threshold per endpoint name makes k6 print that
// endpoint's latency separately in the end-of-test summary.
const ENDPOINTS = ['/airports/{code}/routes', '/airports?q', '/airports/{code}', '/airlines/{id}/routes', '/stats/*', '/connections', '/live/aircraft']
const perEndpoint = Object.fromEntries(ENDPOINTS.map((n) => [`http_req_duration{name:${n}}`, ['max>=0']]))

export const options: Options = {
  stages: stages[SCENARIO],
  thresholds: {
    ...perEndpoint,
    ...(SCENARIO === 'baseline'
      ? { http_req_failed: ['rate<0.01'], http_req_duration: ['p(95)<300'] }
      : { http_req_failed: ['rate<0.05'] }), // stress is meant to break; don't fail the run early
  },
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
}

// Real IATA codes of big hubs, so the routes and connections are non-trivial.
const HUBS = ['TLV', 'LHR', 'JFK', 'DXB', 'FRA', 'IST', 'CDG', 'AMS', 'SIN', 'LAX', 'HKG', 'ORD'] as const
const WORDS = ['inter', 'london', 'new', 'air', 'santa', 'king', 'port', 'tel'] as const
const STATS = [
  '/stats/airports/top?by=routes',
  '/stats/routes/distance-histogram?bucket_km=500',
  '/stats/countries?by=routes',
  '/stats/network?limit=500',
] as const

// Map views a user might pan to (minLon,minLat,maxLon,maxLat): Europe,
// the Middle East, the UK, the eastern Mediterranean.
const VIEWS = ['-25,35,40,72', '25,10,65,45', '-11,49,2,61', '20,29,37,42'] as const

const pick = <T>(xs: readonly T[]): T => xs[Math.floor(Math.random() * xs.length)]

type Res = RefinedResponse<ResponseType | undefined>

// `name` groups URLs with different parameters into one series (like the
// API's route label), so k6 doesn't create a time series per airport code.
function get(path: string, name: string): Res {
  return http.get(`${BASE}${path}`, { tags: { name } })
}

// Weighted request mix (sums to 100).
const MIX: ReadonlyArray<[weight: number, run: () => Res]> = [
  [25, () => get(`/airports/${pick(HUBS)}/routes`, '/airports/{code}/routes')],
  [15, () => get(`/airports?q=${pick(WORDS)}`, '/airports?q')],
  [10, () => get(`/airports/${pick(HUBS)}`, '/airports/{code}')],
  [10, () => get(`/airlines/${1 + Math.floor(Math.random() * 5000)}/routes`, '/airlines/{id}/routes')],
  [15, () => get(pick(STATS), '/stats/*')],
  [10, () => get(`/live/aircraft?bbox=${pick(VIEWS)}`, '/live/aircraft')],
  [15, () => {
    const from = pick(HUBS)
    let to = pick(HUBS)
    while (to === from) to = pick(HUBS)
    return get(`/connections?from=${from}&to=${to}&max_stops=${pick([1, 2])}`, '/connections')
  }],
]

function choose(): () => Res {
  let r = Math.random() * 100
  for (const [w, run] of MIX) {
    if ((r -= w) < 0) return run
  }
  return MIX[0][1]
}

export default function (): void {
  const res = choose()()
  // Unknown airline ids give 404 by design; everything else must be 200.
  check(res, {
    'status 200 or expected 404': (r) => r.status === 200 || (r.status === 404 && String(r.request.url).includes('/airlines/')),
  })
  sleep(1) // "think time" between a user's clicks
}
