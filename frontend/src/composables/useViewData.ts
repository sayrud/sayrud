import { computed, reactive, type Ref } from 'vue'

import { useBaseStore } from '@/stores/base'
import type { SLField, SLRecord, SLView, ViewConfig } from '@/types/bitable'
import { buildGroups, queryRecords, type GroupNode } from '@/utils/engine'

/** Visible fields of the view in field order, the hidden ones are excluded but the primary field is always visible. */
export function visibleFieldsOf(fields: SLField[], view: SLView | null): SLField[] {
  const hidden = new Set(view?.config.hiddenFields ?? [])
  return fields.filter((f, i) => i === 0 || !hidden.has(f.uid))
}

// Records created in each view, they are not hidden by the view filter until switching views.
const keptRecords = reactive(new Map<string, Set<string>>())

/** Shows the record just created, which is not among the tasks focused in their health overview. */
export function keepRecordInView(viewUID: string, recordUID: string) {
  useBaseStore().focusProblem(null)
  if (!keptRecords.has(viewUID)) keptRecords.set(viewUID, new Set())
  keptRecords.get(viewUID)!.add(recordUID)
}

export function clearKeptRecords(viewUID: string) {
  keptRecords.delete(viewUID)
}

/** The conditions of the records shown: the ones of the view, or of the tasks focused in their health overview instead. */
export function conditionsOf(view: SLView): Pick<ViewConfig, 'filter' | 'conjunction'> {
  const focused = useBaseStore().focusedProblem
  return focused ? { filter: focused.filter, conjunction: 'and' } : view.config
}

export function useViewData(view: Ref<SLView | null>) {
  const store = useBaseStore()

  const visibleFields = computed(() => visibleFieldsOf(store.fields, view.value))

  const rows = computed<SLRecord[]>(() => {
    const v = view.value
    if (!v) return store.records
    const { filter, conjunction } = conditionsOf(v)
    return queryRecords(store.ctx, store.records, {
      filter,
      conjunction,
      sort: v.config.sort,
      group: v.type === 'grid' ? v.config.group : [],
      keep: store.focusedProblem ? undefined : keptRecords.get(v.uid),
    })
  })

  const groups = computed<GroupNode[]>(() => {
    const v = view.value
    if (!v || v.type !== 'grid' || !v.config.group.length) return []
    return buildGroups(store.ctx, rows.value, v.config.group)
  })

  /** Filters the card views (kanban and gallery) by the search term. */
  const searchedRows = computed<SLRecord[]>(() => {
    const term = store.search.term.trim().toLowerCase()
    if (!term) return rows.value
    return rows.value.filter((r) =>
      visibleFields.value.some((f) => store.ctx.text(r, f).toLowerCase().includes(term)),
    )
  })

  return { visibleFields, rows, groups, searchedRows }
}
