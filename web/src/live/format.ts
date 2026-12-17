// Display helpers for live values. "–" stands for a value the source
// didn't report (null), never for zero.

const whole = new Intl.NumberFormat('en', { maximumFractionDigits: 0 })
const oneDecimal = new Intl.NumberFormat('en', { minimumFractionDigits: 1, maximumFractionDigits: 1 })

export const MS_TO_KNOTS = 3600 / 1852

export const formatAltitude = (m: number | null) => (m === null ? '–' : `${whole.format(m)} m`)
export const formatSpeed = (ms: number | null) => (ms === null ? '–' : `${whole.format(ms)} m/s`)
export const formatKnots = (ms: number | null) => (ms === null ? '–' : `${whole.format(ms * MS_TO_KNOTS)} kn`)
export const formatHeading = (deg: number | null) => (deg === null ? '–' : `${whole.format(deg)}°`)
export const formatVerticalRate = (ms: number | null) =>
  ms === null ? '–' : `${ms > 0 ? '+' : ''}${oneDecimal.format(ms)} m/s`

/** "40 s ago", "3 min ago", "2 h ago". */
export function formatAgo(seconds: number): string {
  const s = Math.max(0, Math.round(seconds))
  if (s < 120) return `${s} s ago`
  if (s < 7200) return `${Math.floor(s / 60)} min ago`
  return `${Math.floor(s / 3600)} h ago`
}

export interface Attribution {
  text: string
  href?: string
}

/** The credit line under the globe, by data source (live-ui.md §7). */
export function attribution(source: string | null): Attribution | null {
  switch (source) {
    case 'adsblol':
      return { text: 'Live data: adsb.lol (ODbL)', href: 'https://www.adsb.lol/' }
    case 'replay':
      return { text: 'Simulated traffic' }
    case 'recorded':
      return { text: 'Recorded data' }
    case 'opensky':
      return {
        text:
          'Live data: The OpenSky Network. Schäfer et al., "Bringing Up OpenSky: A Large-scale ADS-B Sensor ' +
          'Network for Research", IPSN 2014.',
        href: 'https://opensky-network.org',
      }
    default:
      return null
  }
}
