import type { FieldAction, SLField, SLRecord } from '@/types/bitable'

/** The most actions of a field, the same as the backend. */
export const MAX_FIELD_ACTIONS = 10

export interface RecordAction {
  field: SLField
  action: FieldAction
}

export const actionsOf = (field: SLField): FieldAction[] => (field.type === 'single_select' ? ((field as SLField<'single_select'>).metadata.actions ?? []) : [])

/** The actions of the fields which the record offers with its current values. */
export function recordActions(fields: SLField[], record: Pick<SLRecord, 'data'>): RecordAction[] {
  return fields.flatMap((field) =>
    actionsOf(field)
      .filter((action) => !action.options?.length || action.options.includes(String(record.data[field.uid] ?? '')))
      .map((action) => ({ field, action })),
  )
}

/** Leaves out the empty settings of the edited actions. */
export function cleanActions(actions: FieldAction[]): FieldAction[] {
  return actions.map(({ uid, name, icon, confirm, options }) => ({
    uid,
    name: name.trim(),
    ...(icon && { icon }),
    ...(confirm?.trim() && { confirm: confirm.trim() }),
    ...(options?.length && { options }),
  }))
}
