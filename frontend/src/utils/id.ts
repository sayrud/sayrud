const CHARS = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'

export function randstr(length: number): string {
  let out = ''
  const bytes = crypto.getRandomValues(new Uint8Array(length))
  for (let i = 0; i < length; i++) out += CHARS[bytes[i]! % CHARS.length]
  return out
}

// The prefixes and lengths are the same as the BeforeCreate hooks of the backend.
export const newTableUID = () => 'tbl' + randstr(13)
export const newFieldUID = () => 'fld' + randstr(7)
export const newRecordUID = () => 'rec' + randstr(11)
export const newOptionUID = () => 'opt' + randstr(6)
export const newActionUID = () => 'act' + randstr(7)
export const newViewUID = () => 'viw' + randstr(10)
export const newProjectUID = () => 'prj' + randstr(10)

/** Returns a random UUID v4, falling back to getRandomValues where crypto.randomUUID is missing outside secure contexts. */
export function uuid(): string {
  if (crypto.randomUUID) return crypto.randomUUID()
  const b = crypto.getRandomValues(new Uint8Array(16))
  b[6] = (b[6]! & 0x0f) | 0x40
  b[8] = (b[8]! & 0x3f) | 0x80
  const h = [...b].map((x) => x.toString(16).padStart(2, '0')).join('')
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}
