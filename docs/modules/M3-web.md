# M3: The web frontend

**Goal:** a small, typed React app over the static API: a globe to explore
routes, tables for airports and airlines. Built against `api/openapi.yaml`
with a mocked API, before the real Go API existed.

Reading time: about 20 minutes.

```mermaid
flowchart LR
    P["Page<br/>ExplorePage, AirportPage, ..."] -->|"useAirportRoutes('TLV')"| H["Hook<br/>api/hooks.ts"]
    H -->|cache hit| C[("React Query cache")]
    H -->|"cache miss: api.GET(...)"| CL["Typed client<br/>api/client.ts (openapi-fetch)"]
    CL -->|"fetch /api/v1/..."| API["Go API<br/>(or the fixture mock in tests)"]
    API -->|"JSON / problem+json"| CL
    CL -->|"data or ApiError"| H
    H -->|"{ data, isPending, error }"| P
    P -->|"pure transform: destinationArcs()"| G["Globe (lazy chunk)<br/>react-globe.gl + three.js"]
```

## 1. Layout

```
web/src/
  main.tsx            entry: QueryClient + Router providers, optional mock API
  App.tsx             the route table (URL -> page)
  api/
    schema.d.ts       GENERATED from api/openapi.yaml, never edit
    client.ts         openapi-fetch client + type aliases (Airport, Route, ...)
    errors.ts         ApiError (status + problem+json), unwrap(), retry policy
    hooks.ts          one React Query hook per endpoint
    queryClient.ts    cache defaults
  pages/              one component per URL, plus its tests
  components/         shared UI: DataTable, AirportSearch, States, Layout
    globe/            Globe (wrapper), GlobeView (lazy, three.js), arcs.ts (pure)
  lib/                small helpers: formatting, debounce, WebGL check, prefs
  mocks/              fixture copy + an in-memory fake of the API
  test/               Vitest setup and render helpers
```

| URL | Page | Data |
|---|---|---|
| `/` (`?airport=TLV`) | Explore: globe, search, destinations panel | `/airports?q=`, `/airports/{code}/routes` |
| `/airports/:code` | Airport: facts, stats, destinations table, out/in toggle | `/airports/{code}`, `/airports/{code}/routes` |
| `/airlines` | Airlines: search, country and status filters, "Load more" | `/countries`, `/airlines` (cursor) |
| `/airlines/:id` | Airline: stats, network globe, routes table | `/airlines/{id}`, `/airlines/{id}/routes` |

Dependencies added: `react-router` 8, `@tanstack/react-query` 5,
`@tanstack/react-table` 9, `react-globe.gl` 2 with `three` 0.187,
`world-atlas` + `topojson-client` (country outlines); for tests `vitest` 5,
`jsdom`, Testing Library.

## 2. React ideas, compared to the backend

- **Components are functions** that take props (arguments) and return UI.
  React calls them again whenever their inputs change; the result is
  compared with the screen and only the difference is applied. Think of a
  template rendered on every request, except the "request" is a state change.
- **Hooks** are functions whose names start with `use`. They let a component
  keep state (`useState`), run side effects (`useEffect`, like a goroutine
  started and cancelled with the component), or remember a computed value
  (`useMemo`, a per-component cache). Rule: call them in the same order on
  every render, so never inside an `if`. `oxlint` checks this.
- **State in the URL.** The selected airport (`?airport=TLV`) and the
  direction (`?direction=in`) live in the query string, not in component
  state, so views can be bookmarked and the back button works. Same idea as
  a stateless handler: the request carries everything.
- **The route table** in `App.tsx` maps URL patterns to pages, like a Go
  `ServeMux`; `:code` becomes `useParams().code`.

## 3. Data: generated types + React Query

- **Generated types.** `npm run gen:api` turns `openapi.yaml` into
  `schema.d.ts`. `openapi-fetch` uses it, so
  `api.GET('/airports/{code}', { params: { path: { code } } })` is checked
  at compile time: a wrong path, a missing parameter or a misspelled field
  fails `npm run build`. It plays the role sqlc plays on the Go side.
- **Errors.** openapi-fetch returns `{ data, error, response }`, a lot like
  Go's `(value, err)`. `unwrap()` turns that into "return data or throw
  `ApiError`". `ApiError` keeps the status and the problem+json body, and
  `<ErrorState>` shows its `detail`. 4xx errors are not retried; others
  are retried twice.
- **React Query** is a cache in front of the client:
  - The *query key* (`['airport', 'TLV']`) is the cache key. Two components
    asking for the same key share one request and one result.
  - Data stays "fresh" for 10 minutes (it's a static 2014 snapshot), so
    going back to a page is instant and makes no request.
  - Each query gets an `AbortSignal`; leaving a page cancels its requests,
    like a cancelled `context.Context`.
  - `useInfiniteQuery` (airlines list) keeps every page loaded so far and
    asks for the next one with the last `next_cursor`. Filters are sent again
    with every page, because a cursor carries no filters.

## 4. The globe: lazy, light and optional

- **Lazy loading.** three.js and react-globe.gl are ~2.2 MB minified.
  `React.lazy(() => import('./GlobeView'))` makes Vite put them in a separate
  file that downloads only when a globe is first shown. `<Suspense>` shows
  "Loading globe…" until then. The first page load stays at ~360 KB.
- **Pure transforms.** `arcs.ts` turns API responses into arcs and points,
  with no React or three.js, so it's unit-tested directly.
  - `destinationArcs`: one arc per destination (the API already groups by
    airport pair). The hover label shows destination, distance, airlines.
  - `networkArcs`: an airline returns one row per route, so A→B and B→A are
    two rows. The globe draws one arc per unordered pair.
  - `capArcs`: at most 300 arcs at once (the busiest first), with a
    "Showing the 300 busiest of N routes" caption.
- **Built for a weak GPU.** The development laptop's Intel Arc GPU is
  unreliable, and with hardware acceleration off the browser runs WebGL in
  software. So:
  - **WebGL is checked first** (`lib/webgl.ts` tries to create a `webgl2`
    or `webgl` context). Without it, the globe chunk is never downloaded; a
    notice explains why and the panel and tables work as usual.
  - **A "Globe on/off" switch** in the header, remembered in
    `localStorage`, runs the app tables-only.
  - **Cheap rendering:** pixel ratio capped at 1.5, no antialiasing, a
    low-power GPU hint, no arc animation, plain lines (not tubes) above 150
    arcs, and merged point meshes above 300 points.
  - **The Earth texture is drawn locally:** a 1024×512 canvas painted from
    the bundled Natural Earth outlines (no CDN, no image file). It is one
    textured sphere instead of hundreds of country meshes.

## 5. Tables

TanStack Table is *headless*: it sorts and models rows; we write the
`<table>` HTML. `DataTable<T>` is generic over the row type, like a Go
generic function, so each column is type-checked against `Destination`,
`Route` or `AirlineSummary`. Only the sorting feature is registered (v9 is
modular). Number columns sort descending on the first click, text columns
ascending. The airlines list turns sorting off: it is server-ordered and
paginated, so sorting the loaded part would mislead.

## 6. Mocks and tests

- `mocks/fixture.ts` is a TypeScript copy of `static_small.sql`;
  `mocks/handlers.ts` is a small fake of the API (filters, ordering, opaque
  cursors, 400 and 404 problems). Its search is a substring match and its
  distances use haversine, so they may differ from PostGIS by a few km.
- Tests swap `globalThis.fetch` for the fake, so the real client, hooks and
  pages run unchanged. `react-globe.gl` is replaced with a stub that renders
  its arcs as a list: jsdom has no WebGL, and tests never touch the GPU.
- `npm run dev:mock` runs the UI on the same fake, without a backend.
- 58 tests: transforms, errors, hooks (paging, filters, errors), each page
  (search, sorting, direction toggle, "Load more", empty and error states),
  WebGL detection and the globe toggle.

## Questions to test yourself
1. The Explore page and the Airport page both call `useAirportRoutes('TLV')`.
   How many HTTP requests happen if you open one and then the other, and why?
2. Why does the airlines page send `country` and `active` again with every
   "Load more", and what would break if it sorted the loaded rows itself?
3. What does a visitor without WebGL download, and what do they see?
