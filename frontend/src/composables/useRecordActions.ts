import { Modal } from '@arco-design/web-vue'

import { actionIcon } from '@/components/record/actionIcons'
import type { MenuItem } from '@/composables/useContextMenu'
import { useBaseStore } from '@/stores/base'
import type { SLRecord } from '@/types/bitable'
import { recordActions, type RecordAction } from '@/utils/recordActions'

/** The actions of the records by which the members ask the bots and the workflows for something. */
export function useRecordActions() {
  const store = useBaseStore()

  /** The public visitors ask for nothing. */
  const available = (record: SLRecord) => (store.isPublic ? [] : recordActions(store.fields, record))
  /** Asking twice for the same does not help. */
  const isRequested = (record: SLRecord, { field, action }: RecordAction) => record.request?.fieldUID === field.uid && record.request.actionUID === action.uid

  function run(record: SLRecord, { field, action }: RecordAction) {
    const ask = () => store.requestRecord(record.uid, { fieldUID: field.uid, actionUID: action.uid })
    if (!action.confirm) void ask()
    else Modal.warning({ title: action.name, content: action.confirm, hideCancel: false, okText: action.name, onOk: ask })
  }

  const menuItems = (record: SLRecord): MenuItem[] =>
    available(record).map((item) => ({ label: item.action.name, icon: actionIcon(item.action.icon), disabled: isRequested(record, item), onClick: () => run(record, item) }))

  return { available, isRequested, run, menuItems }
}
