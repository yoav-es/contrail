import { DEFAULT_RADIUS_KM, PRESETS, presetOf, RADII_KM, type Area } from '../../live/area'
import { Toggle } from '../Toggle'

const CUSTOM = 'custom'
const radiusOptions = RADII_KM.map((r) => ({ value: r as number, label: `${r.toLocaleString('en')} km` }))

interface Props {
  area: Area | null
  onChange: (area: Area | null) => void
}

/**
 * Chooses the part of the world the Live page shows: a preset, or the
 * point last clicked on the globe ("Picked point"), and a radius.
 */
export function AreaPicker({ area, onChange }: Props) {
  const preset = presetOf(area)
  const radiusKm = area?.radiusKm ?? DEFAULT_RADIUS_KM
  return (
    <div className="live-area">
      <label>
        Area{' '}
        <select
          value={preset?.id ?? CUSTOM}
          onChange={(e) => {
            const p = PRESETS.find((x) => x.id === e.target.value)
            if (p) onChange(p.centre && { ...p.centre, radiusKm })
          }}
        >
          {PRESETS.map((p) => (
            <option key={p.id} value={p.id}>
              {p.label}
            </option>
          ))}
          {!preset && (
            <option value={CUSTOM} disabled>
              Picked point ({area ? `${area.lat.toFixed(1)}°, ${area.lon.toFixed(1)}°` : ''})
            </option>
          )}
        </select>
      </label>
      {area && (
        <Toggle label="Radius" options={radiusOptions} value={radiusKm} onChange={(r) => onChange({ ...area, radiusKm: r })} />
      )}
      <p className="muted">Click the Earth to centre the area there.</p>
    </div>
  )
}
