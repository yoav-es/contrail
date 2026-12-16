# M3 report: Web frontend

**Built by:** the web agent (code, tests, the [module doc](../modules/M3-web.md)). Integrated by the lead.
**Branch:** `feat/m3-web`

## What was done
- **Pages:**
  - **Explore (`/`):** a globe plus airport search. Selecting an airport draws arcs to its destinations, with a side panel; the selection and direction are kept in the URL.
  - **Airport (`/airports/:code`):** details, stats, and a sortable destinations table with an out/in toggle.
  - **Airlines (`/airlines`):** search, country and active filters, and "Load more" using the API's cursor.
  - **Airline (`/airlines/:id`):** details, stats, its network on the globe, and a routes table.
  - A 404 page.
- **Data layer:** every call goes through the typed `openapi-fetch` client generated from `api/openapi.yaml`. React Query hooks wrap the client, one per endpoint, with cursor paging through `useInfiniteQuery`. Errors show the problem+json `detail`.
- **Globe** (react-globe.gl):
  - lazy-loaded, so three.js isn't in the first download
  - WebGL is detected before loading; without it the globe is skipped with a notice, and everything else works
  - light rendering: pixel ratio capped at 1.5, no arc animation, at most 300 arcs ("showing the 300 busiest of N")
  - a bundled 1024×512 Earth texture drawn from Natural Earth outlines, with no CDN
- **Mocks and tests:** an in-memory fake API built from the fixture, used by the tests and by `npm run dev:mock`. Tests run in Vitest with jsdom, with the globe stubbed.
- **Footer:** the OurAirports (public domain) and OpenFlights (ODbL) attribution.

## Verified
| Check | Result |
|---|---|
| `npm run lint`, `npm run build` (typecheck) | Pass |
| `npm test` | 58 tests in 9 files pass (about 3 s) |
| Generated API types | Unchanged (`npm run gen:api` gives no diff) |
| Served by nginx in Compose with the real API | Pages and SPA routes return 200, `/api` is proxied, the attribution is in the bundle |
| **What it looks like** | **Not yet checked by anyone.** Agents may not open browsers. Your check in the browser is the open item. |

**Bundle sizes:**
- First download: `index.js` 358 kB (113 kB gzip), CSS 8 kB.
- Globe chunk (mostly three.js), lazy: 2.2 MB (621 kB gzip). Vite warns about its size. The warning is left on on purpose, so a growing first download still triggers it.

## Problems and solutions (by the agent)
| Problem | Solution |
|---|---|
| Node's `Request` (used in tests) rejects relative URLs | The client builds its base URL from the page's own address, `window.location.origin`. It still works behind nginx. |
| openapi-fetch captures `fetch` when the client is created, so the mocks had no effect | The client looks up `globalThis.fetch` on each call |
| TanStack Table v9 has a new API | Followed the docs shipped with the package. Number columns sort descending on the first click. |
| Countries crossing the antimeridian (the 180° line, e.g. Russia and Fiji) drew a stripe across the texture | Unwrap those outlines; covered by a test |

**Found in your visual check**

| Problem | Solution |
|---|---|
| Turning the globe off and on left it blank. The same thing happened when a page loaded with the globe off. | The size hook watched only the first container element, so the new one was drawn at 0×0. It now uses a callback ref, which measures each new element. |
| The on/off switch was only there for the GPU worry, which turned out not to apply to WebGL | Removed the switch. The no-WebGL fallback stays. |

## Changes from the plan
- **Added beyond the plan:** WebGL detection and light rendering, after the GPU discussion. The arc cap also keeps big airline networks readable.
- **CI:** the `web` job now runs `npm test`.

## Open items
1. **Your visual check:** done. It found the globe toggle bug; the toggle is now removed and the size hook fixed.
2. **Contract gaps the agent reported:**
   - There's no "all airports with routes" endpoint, so the Explore globe is empty until you pick an airport. A candidate for the wave-2 contract (M4).
   - The mock computes distances with the haversine formula, which can differ from PostGIS by a few km. This only affects mocks.
3. **Bundle:** keep the 2.2 MB lazy globe chunk, or consider MapLibre later. My recommendation is to keep it, since it only loads when the globe is on.
