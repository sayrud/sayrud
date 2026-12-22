/** The event types the writes produce, in the order shown; the reserved types are delivered when the event types are left empty. */
export const WEBHOOK_EVENT_TYPES = [
  'record.created',
  'record.updated',
  'record.deleted',
  'comment.created',
  'comment.updated',
  'comment.deleted',
  'table.deleted',
] as const

export type WebhookEventType = (typeof WEBHOOK_EVENT_TYPES)[number]

export type WebhookStatus = 'active' | 'failing' | 'paused' | 'disabled'

/** The longest URL and description accepted by the server. */
export const WEBHOOK_URL_MAX = 2048
export const WEBHOOK_DESCRIPTION_MAX = 200

/** Reports whether the URL is accepted by the server: http or https with a host, without credentials or a fragment. */
export function isValidWebhookURL(raw: string): boolean {
  const value = raw.trim()
  if (!value || value.length > WEBHOOK_URL_MAX) return false
  let url: URL
  try {
    url = new URL(value)
  } catch {
    return false
  }
  return (url.protocol === 'http:' || url.protocol === 'https:') && !!url.hostname && !url.username && !url.password && !url.hash && !value.includes('#')
}

/** Returns the event types to save: selecting all the produced types is saved as empty, which also delivers the types added later. */
export function normalizeEventTypes(selected: readonly string[]): string[] {
  const known = WEBHOOK_EVENT_TYPES.filter((type) => selected.includes(type))
  return known.length === WEBHOOK_EVENT_TYPES.length ? [] : known
}

/** Returns the event types checked in the form, all of them when the webhook delivers every type. */
export function selectedEventTypes(saved: readonly string[]): string[] {
  return saved.length ? WEBHOOK_EVENT_TYPES.filter((type) => saved.includes(type)) : [...WEBHOOK_EVENT_TYPES]
}

/** The tag color of a status. */
export function webhookStatusColor(status: WebhookStatus): string {
  return { active: 'green', failing: 'orange', paused: 'gray', disabled: 'red' }[status]
}

/** Reports whether the deliveries can be resumed, i.e. paused, retrying or disabled. */
export function canResume(status: WebhookStatus): boolean {
  return status !== 'active'
}

/** Returns the host of the URL for display, or the URL itself if it can not be parsed. */
export function webhookHost(raw: string): string {
  try {
    return new URL(raw).host || raw
  } catch {
    return raw
  }
}

/** The example of verifying a delivery, shown in the help of the form. */
export const VERIFY_SAMPLE = `import hmac, hashlib, time

def verify(secret: str, body: bytes, header: str, tolerance: int = 300) -> bool:
    parts = [p.split("=", 1) for p in header.split(",")]
    t = next((v for k, v in parts if k == "t"), None)
    if t is None or abs(time.time() - int(t)) > tolerance:
        return False
    expected = hmac.new(secret.encode(), f"{t}.".encode() + body, hashlib.sha256).hexdigest()
    return any(k == "v1" and hmac.compare_digest(v, expected) for k, v in parts)`

/** The signature header format, shown in the help of the form. */
export const SIGNATURE_FORMAT = 'Sayrud-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>'
