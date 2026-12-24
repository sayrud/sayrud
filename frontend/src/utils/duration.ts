const UNITS = [
  { unit: 'day', seconds: 86_400 },
  { unit: 'hour', seconds: 3_600 },
  { unit: 'minute', seconds: 60 },
]

/** A length of time in the largest unit it fills with at most one decimal, e.g. 1.4 days, so that the lengths can be compared. */
export function durationText(seconds: number, locale: string): string {
  const { unit, seconds: size } = UNITS.find((u) => seconds >= u.seconds) ?? UNITS.at(-1)!
  return new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'long', maximumFractionDigits: unit === 'minute' ? 0 : 1 }).format(seconds / size)
}
