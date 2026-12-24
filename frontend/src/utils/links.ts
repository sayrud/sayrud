// Values of the url fields: a web address and an optional title.

import type { LinkValue } from '@/types/bitable'

/** Only web addresses, as the values become links of the page. It is the same as the backend routeutil/url.go. */
const URL_PATTERN = /^https?:\/\/[^\s/?#]+\S*$/i
/** A single Markdown link, the text form of a value with a title. */
const MARKDOWN_LINK = /^\[(.*)\]\((\S+)\)$/
const MAX_URL_LENGTH = 2048
export const MAX_LINK_TITLE_LENGTH = 500

/** Builds the value of a url field as the backend stores it, or null if the address is not a web address. */
export function newLink(address: string, title = ''): LinkValue | null {
  const url = address.trim()
  if (!URL_PATTERN.test(url) || url.length > MAX_URL_LENGTH) return null
  const text = title.replace(/\s+/g, ' ').trim().slice(0, MAX_LINK_TITLE_LENGTH)
  return text ? { url, title: text } : { url }
}

/** Reads a cell value, null if it is empty or not a link. */
export function linkOf(value: unknown): LinkValue | null {
  if (!value || typeof value !== 'object') return null
  const { url, title } = value as Partial<LinkValue>
  return typeof url === 'string' ? newLink(url, typeof title === 'string' ? title : '') : null
}

/** Text form of a link: its address, or a Markdown link if it has a title. parseLink reads it back. */
export function linkText(value: unknown): string {
  const link = linkOf(value)
  if (!link) return ''
  return link.title ? `[${link.title}](${link.url})` : link.url
}

/** Parses an address, one without a scheme starting with www., or a Markdown link; null for the other texts. */
export function parseLink(text: string): LinkValue | null {
  const t = text.trim()
  const m = MARKDOWN_LINK.exec(t)
  const address = m ? m[2]! : t
  return newLink(/^www\../i.test(address) ? `https://${address}` : address, m?.[1])
}

/** Address typed by a user, who may leave out the scheme before a domain name. */
export function completeAddress(text: string): string {
  const t = text.trim()
  return /^(?:[a-z\d-]+\.)+[a-z\d-]{2,}(?::\d+)?(?:[/?#]|$)/i.test(t) ? `https://${t}` : t
}

/** Whether the address refers to a record of this site, whose title and stage can be looked up with it. */
export function isReference(url: string, origin = window.location.origin): boolean {
  if (!url.startsWith(`${origin}/base/`)) return false
  const { searchParams } = new URL(url)
  return searchParams.has('record') && searchParams.has('ref')
}

export type LinkKind = 'github_pr' | 'github_issue' | 'github' | 'chat' | 'web'

const GITHUB = /^(?:www\.)?github\.com(?:\/|$)/i
const GITHUB_THREAD = /^(?:www\.)?github\.com\/([\w.-]+\/[\w.-]+)\/(pull|issues)\/(\d+)(?![\w-])/i
/** Messages and conversations of the common chat apps, their other pages such as documents are plain links. */
const CHATS = [
  /^(?:[\w-]+\.)?slack\.com\/(?:archives|client)\//i,
  /^applink\.(?:feishu\.cn|larksuite\.com|larkoffice\.com)\//i,
  /^work\.weixin\.qq\.com\//i,
  /^(?:im|n|qr)\.dingtalk\.com\//i,
  /^(?:t|telegram)\.me\//i,
  /^(?:discord\.com\/channels|discord\.gg)\//i,
  /^teams\.(?:microsoft|live)\.com\//i,
]

const withoutScheme = (url: string) => url.replace(/^https?:\/\//i, '')

export function linkKind(url: string): LinkKind {
  const address = withoutScheme(url)
  const thread = GITHUB_THREAD.exec(address)
  if (thread) return thread[2]!.toLowerCase() === 'pull' ? 'github_pr' : 'github_issue'
  if (GITHUB.test(address)) return 'github'
  return CHATS.some((pattern) => pattern.test(address)) ? 'chat' : 'web'
}

/** Text shown for a link: its title, owner/repo#number for the GitHub pull requests and issues, or the address without the scheme. */
export function linkLabel(link: LinkValue): string {
  if (link.title) return link.title
  const address = withoutScheme(link.url)
  const thread = GITHUB_THREAD.exec(address)
  return thread ? `${thread[1]}#${thread[3]}` : address.replace(/\/$/, '')
}
