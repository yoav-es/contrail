// Colours for SVG charts. SVG presentation attributes can't read CSS
// variables, so these mirror the tokens in index.css. Keep them in sync.
export const chartTheme = {
  bar: '#f4b860', // --accent: one series per chart, so one hue
  barHover: '#f7cb8a',
  grid: '#22324f', // --border
  axis: '#7d8aa3', // --muted
  label: '#c9d4e5', // --text
  surface: '#111b2e', // --surface
  reference: '#7d8aa3',
  fontSize: 12,
} as const

/** Bars are never thicker than this (thin marks, the rest of the band is air). */
export const MAX_BAR_PX = 24

/** The part of Recharts' tooltip props our tooltip content reads. */
export interface TooltipProps {
  active?: boolean
  payload?: readonly { payload?: unknown }[]
}
