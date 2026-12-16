// Tiny smoke test: a few requests, to check the pipeline end to end.
import http from 'k6/http'
import { check, sleep } from 'k6'
import type { Options } from 'k6/options'

const BASE = __ENV.BASE_URL ?? 'http://api:8080/api/v1'

export const options: Options = {
  vus: 2,
  duration: '10s',
  thresholds: { http_req_failed: ['rate<0.01'] },
}

export default function (): void {
  const res = http.get(`${BASE}/airports/TLV`, { tags: { name: '/airports/{code}' } })
  check(res, { 'status is 200': (r) => r.status === 200 })
  sleep(0.5)
}
