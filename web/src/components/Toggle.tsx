interface Props<T extends string | number> {
  /** Accessible name of the group, e.g. "Rank airports by". */
  label: string
  options: readonly { value: T; label: string }[]
  value: T
  onChange: (value: T) => void
}

/** A row of mutually exclusive buttons (the pill switch used across pages). */
export function Toggle<T extends string | number>({ label, options, value, onChange }: Props<T>) {
  return (
    <div className="toggle" role="group" aria-label={label}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={value === o.value} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </div>
  )
}
