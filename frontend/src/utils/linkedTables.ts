// Tables of the records linked by the relation fields of the current table, kept in sync by the base store.

import { shallowRef } from 'vue'

import type { RelationMetadata, SLField, SLRecord } from '@/types/bitable'
import { t } from '../i18n/translate.ts'

/** A linked table, a new object replaces it when its fields or records change. */
export interface LinkedTable {
  uid: string
  fields: SLField[]
  records: SLRecord[]
  byUID: Map<string, SLRecord>
  title: (record: SLRecord) => string
  /** UID of the record with the UID or the title, the first one if many have the title. */
  find: (text: string) => string | undefined
}

/** The linked tables loaded so far keyed by UID. The whole map is replaced on every change, so the computed values reading it are refreshed. */
export const linkedTables = shallowRef(new Map<string, LinkedTable>())

export const relationOf = (field: SLField) => field.metadata as RelationMetadata

/** UIDs of a relation value, the invalid items are skipped. */
export function recordUIDs(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : []
}

export function linkedTableOf(field: SLField): LinkedTable | undefined {
  return linkedTables.value.get(relationOf(field).tableUID)
}

/** Creates a linked table with its titles computed once. The titles may read other linked tables through the formulas, a title leading back to itself is empty. */
export function newLinkedTable(uid: string, fields: SLField[], records: SLRecord[], titleOf: (record: SLRecord) => string): LinkedTable {
  const titles = new Map<string, string>()
  const pending = new Set<string>()
  let byTitle: Map<string, string> | undefined
  return {
    uid,
    fields,
    records,
    byUID: new Map(records.map((r) => [r.uid, r])),
    find(text) {
      if (!byTitle) {
        byTitle = new Map(records.map((r) => [r.uid, r.uid]))
        for (const r of records) {
          const title = this.title(r)
          if (title && !byTitle.has(title)) byTitle.set(title, r.uid)
        }
      }
      return byTitle.get(text)
    },
    title(record) {
      const known = titles.get(record.uid)
      if (known !== undefined) return known
      if (pending.has(record.uid)) return ''
      pending.add(record.uid)
      try {
        const title = titleOf(record)
        titles.set(record.uid, title)
        return title
      } finally {
        pending.delete(record.uid)
      }
    },
  }
}

export interface LinkedRecord {
  uid: string
  title: string
  /** Absent if the record is not loaded, e.g. its table is not in the share. */
  record?: SLRecord
}

/** The records linked by the value in order. */
export function linkedRecords(field: SLField, value: unknown): LinkedRecord[] {
  const table = linkedTableOf(field)
  return recordUIDs(value).map((uid) => {
    const record = table?.byUID.get(uid)
    return { uid, record, title: record ? table!.title(record) || t('record.untitled') : '' }
  })
}

/** Titles of the linked records joined by ", ", the records not loaded are skipped. */
export function relationText(field: SLField, value: unknown): string {
  return linkedRecords(field, value).map((r) => r.title).filter(Boolean).join(', ')
}

/** Parses the text of a cell as the linked records, the same as the backend: the whole text is matched with the titles and the UIDs first, and then its parts. */
export function parseRecords(field: SLField, text: string): string[] {
  const table = linkedTableOf(field)
  const all = text.trim()
  if (!table || !all) return []
  const whole = table.find(all)
  if (whole) return [whole]
  const uids: string[] = []
  for (const part of all.split(/[,，、;；\n]/)) {
    const uid = table.find(part.trim())
    if (!uid || uids.includes(uid)) continue
    uids.push(uid)
    if (!relationOf(field).multiple) break
  }
  return uids
}
