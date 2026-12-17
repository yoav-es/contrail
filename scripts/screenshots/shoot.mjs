// Takes the README screenshots from the running Docker stack.
//
// Run it with ./run.sh (or run.ps1): it starts the official Playwright image,
// so nothing is installed on the host. Chromium there has no GPU and draws
// WebGL (the globe) with SwiftShader, on the CPU.
//
// Images go to docs/images/. Rerun after UI changes so they stay current.
import { chromium } from 'playwright'
import { mkdir } from 'node:fs/promises'

const WEB = process.env.WEB_URL ?? 'http://host.docker.internal:3000'
const GRAFANA = process.env.GRAFANA_URL ?? 'http://host.docker.internal:3001'
const OUT = process.env.OUT_DIR ?? '/repo/docs/images'
const VIEWPORT = { width: 1440, height: 900 }

const shots = [
  {
    name: 'explore',
    url: `${WEB}/?airport=TLV`, // a selected airport draws its routes
    ready: async (page) => page.locator('canvas').first().waitFor(),
    settleMs: 5000, // the globe's intro animation and the arcs
  },
  {
    name: 'live',
    // A sparse ocean area: the ring and single planes stand out.
    url: `${WEB}/live?lat=45&lon=-30&r=2000`,
    ready: async (page) => page.getByText(/aircraft in this area/).waitFor(),
    settleMs: 4000, // the globe turns to the area
  },
  {
    name: 'live-aircraft',
    url: `${WEB}/live?lat=48&lon=10&r=1000`,
    ready: async (page) => {
      await page.getByText(/aircraft in this area/).waitFor()
      await page.getByRole('table', { name: 'Aircraft' }).getByRole('row').nth(1).click()
      await page.getByText(/^Track: \d/).waitFor()
      await page.evaluate(() => window.scrollTo(0, 0)) // the click scrolled to the table
    },
    settleMs: 3000,
  },
  {
    name: 'airport',
    url: `${WEB}/airports/TLV`,
    ready: async (page) => page.getByRole('heading', { level: 1 }).waitFor(),
    settleMs: 5000,
  },
  {
    name: 'connections',
    url: `${WEB}/connections?from=TLV&to=JFK`,
    ready: async (page) => page.getByRole('heading', { level: 1 }).waitFor(),
    settleMs: 5000,
  },
  {
    name: 'stats',
    url: `${WEB}/stats`,
    ready: async (page) => page.getByRole('heading', { level: 1, name: 'Stats' }).waitFor(),
    settleMs: 3000,
  },
  {
    name: 'grafana-live',
    // Anonymous read-only access is on for local use (docker-compose.yml).
    url: `${GRAFANA}/d/contrail-live?orgId=1&from=now-1h&to=now&kiosk`,
    ready: async (page) => page.locator('.react-grid-layout').first().waitFor(),
    settleMs: 6000, // panels query Prometheus
  },
]

const browser = await chromium.launch({
  // WebGL without a GPU: ANGLE on SwiftShader (software, CPU only).
  args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--ignore-gpu-blocklist'],
})
await mkdir(OUT, { recursive: true })
let failed = 0
for (const shot of shots) {
  const page = await browser.newPage({ viewport: VIEWPORT, colorScheme: 'dark' })
  try {
    await page.goto(shot.url, { waitUntil: 'domcontentloaded', timeout: 30_000 })
    await shot.ready(page)
    await page.waitForTimeout(shot.settleMs)
    await page.screenshot({ path: `${OUT}/${shot.name}.png` })
    console.log(`ok   ${shot.name}`)
  } catch (err) {
    failed++
    console.log(`FAIL ${shot.name}: ${err.message.split('\n')[0]}`)
  } finally {
    await page.close()
  }
}
await browser.close()
process.exit(failed ? 1 : 0)
