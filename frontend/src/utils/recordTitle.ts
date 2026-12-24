import type { SLRecord } from '@/types/bitable'
import { userName } from './directory.ts'
import type { TableContext } from './engine.ts'
import { cellValue } from './format.ts'
import { linkLabel, linkOf } from './links.ts'
import { markdownText } from './markdownText.ts'

/** Title of a record in the cards and the detail: the primary field on a single line, empty if it has no value. */
export function recordTitle(ctx: TableContext, record: SLRecord): string {
  const field = ctx.fields[0]
  if (!field) return ''
  const value = cellValue(record, field)
  if (field.type === 'long_text') return markdownText(typeof value === 'string' ? value : '', userName).split('\n', 1)[0]!
  const link = field.type === 'url' ? linkOf(value) : null
  return link ? linkLabel(link) : ctx.text(record, field)
}
