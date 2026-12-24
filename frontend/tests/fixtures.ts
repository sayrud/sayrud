import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

import type { FieldType, QueryFilter, QuerySort, RecordWriter, SLField, SLRecord, UserBrief } from '../src/types/bitable.ts'
import { addResolved, resetDirectory, setMembers } from '../src/utils/directory.ts'
import { queryRecords, TableContext } from '../src/utils/engine.ts'
import { linkedTables, newLinkedTable } from '../src/utils/linkedTables.ts'
import { recordTitle } from '../src/utils/recordTitle.ts'

// The fixtures are shared with the backend tests, so both implementations of the filters and formulas are checked against the same cases.
const testdata = (name: string) => JSON.parse(readFileSync(new URL(`../../internal/db/testdata/${name}`, import.meta.url), 'utf8'))

export interface FixtureField {
  uid: string
  type: FieldType
  metadata: Record<string, unknown>
}

export const toField = (f: FixtureField, position = 0): SLField =>
  ({ uid: f.uid, tableUID: 'tbl', label: f.uid, type: f.type, metadata: f.metadata, position, createdAt: '', updatedAt: '' }) as SLField

export const user = (id: number, userName: string, email: string, isBot = false): UserBrief => ({ id, userName, email, emailMd5: '', color: '#3370ff', isBot })

/** Runs the filter and sort cases of the fixture. */
export function checkFilters(name: string) {
  const fixture = testdata(name) as {
    currentUserId: number
    fields: FixtureField[]
    records: { uid: string; data: SLRecord['data']; createdBy?: RecordWriter; updatedBy?: RecordWriter }[]
    cases: { name: string; currentUserId?: number; matchAny?: boolean; filter?: QueryFilter[]; sort?: QuerySort[]; expect: string[] }[]
  }
  const fields = fixture.fields.map(toField)
  const records: SLRecord[] = fixture.records.map((r) => ({
    uid: r.uid,
    tableUID: 'tbl',
    data: r.data,
    createdAt: '2026-11-03T00:00:00Z',
    updatedAt: '2026-11-03T00:00:00Z',
    createdBy: r.createdBy,
    // The backend keeps the creator as the modifier when no other writer is given.
    updatedBy: r.updatedBy ?? r.createdBy,
  }))
  for (const c of fixture.cases) {
    const ctx = new TableContext(fields, c.currentUserId ?? fixture.currentUserId)
    const got = queryRecords(ctx, records, { filter: c.filter, conjunction: c.matchAny ? 'or' : 'and', sort: c.sort }).map((r) => r.uid)
    if (c.sort) assert.deepEqual(got, c.expect, c.name)
    else assert.deepEqual([...got].sort(), [...c.expect].sort(), c.name)
  }
}

/** Runs the formula cases of the fixture. */
export function checkFormulas(name: string) {
  const fixture = testdata(name) as {
    users: { id: number; userName: string; email: string; isBot: boolean }[]
    memberIds: number[]
    workflows: Record<string, string>
    fields: FixtureField[]
    record: { data: SLRecord['data']; createdAt: string; createdBy: RecordWriter; updatedBy: RecordWriter }
    cases: { exp: string; expect: unknown }[]
    /** The table linked by the relation fields. */
    linked?: { tableUID: string; fields: FixtureField[]; records: { uid: string; data: SLRecord['data'] }[] }
    /** Formulas which can not be evaluated. */
    errors?: string[]
  }
  linkedTables.value = new Map()
  if (fixture.linked) {
    const linkedFields = fixture.linked.fields.map(toField)
    const context = new TableContext(linkedFields)
    const records = fixture.linked.records.map((r): SLRecord => ({ ...r, tableUID: fixture.linked!.tableUID, createdAt: '', updatedAt: '' }))
    linkedTables.value = new Map([[fixture.linked.tableUID, newLinkedTable(fixture.linked.tableUID, linkedFields, records, (r) => recordTitle(context, r))]])
  }
  resetDirectory()
  const users = fixture.users.map((u) => user(u.id, u.userName, u.email, u.isBot))
  setMembers(users.filter((u) => fixture.memberIds.includes(u.id)))
  addResolved(
    users.filter((u) => !fixture.memberIds.includes(u.id)).map((u) => ({ user: u, left: true })),
    Object.entries(fixture.workflows).map(([id, name]) => ({ id: Number(id), name })),
  )
  const fields = [
    ...fixture.fields.map(toField),
    ...fixture.cases.map((c, i) => toField({ uid: `fldFormula${i}`, type: 'formula', metadata: { exp: c.exp } })),
  ]
  const record: SLRecord = { uid: 'rec1', tableUID: 'tbl', ...fixture.record, updatedAt: fixture.record.createdAt }
  const ctx = new TableContext(fields)
  fixture.cases.forEach((c, i) => {
    const result = ctx.formula(record, fields.find((f) => f.uid === `fldFormula${i}`)!)
    assert.equal(result.error, undefined, c.exp)
    assert.deepEqual(result.value, c.expect, c.exp)
  })
  for (const exp of fixture.errors ?? []) {
    const field = toField({ uid: 'fldError001', type: 'formula', metadata: { exp } })
    assert.equal(new TableContext([...fields, field]).formula(record, field).error, '#REF!', exp)
  }
  linkedTables.value = new Map()
}
