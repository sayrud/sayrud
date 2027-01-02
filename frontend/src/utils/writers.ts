import type { SLField, WriterKind } from '@/types/bitable'
import { t } from '../i18n/translate.ts'

/** All the kinds of writers in the order shown to the users, the same as db.WriterKinds of the backend. */
export const WRITER_KINDS: WriterKind[] = ['human', 'bot', 'workflow']

const WRITER_NAMES: Record<WriterKind, () => string> = {
  human: () => t('writers.human'),
  bot: () => t('writers.bot'),
  workflow: () => t('writers.workflow'),
}

export const writerKindName = (kind: WriterKind) => WRITER_NAMES[kind]()

/** Fields written only by the bots or the workflows, the people using the app can not edit them. */
export function isLockedField(field: Pick<SLField, 'writers'>): boolean {
  return !!field.writers?.length && !field.writers.includes('human')
}

/** Tells who fills the locked field. */
export function lockedHint(field: Pick<SLField, 'label' | 'writers'>): string {
  return t('writers.locked', { name: field.label, writers: (field.writers ?? []).map(writerKindName).join(t('writers.separator')) })
}

/** All the kinds of writers are the same as no restriction. */
export function isRestricted(writers: WriterKind[] | undefined): writers is WriterKind[] {
  return !!writers?.length && writers.length < WRITER_KINDS.length
}
