import { computed, reactive, watch } from 'vue'

import type { RecordReference } from '@/api/api'
import { client } from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { isReference } from '@/utils/links'

/** The most links of a request, the same as the backend. */
const BATCH = 100
/** How long a title and a stage are shown before they are looked up again. */
const FRESH = 60_000

/** The records found keyed by link, null for the links leading nowhere. */
const found = reactive(new Map<string, RecordReference | null>())
const checked = new Map<string, number>()
const queue = new Set<string>()
let timer: ReturnType<typeof setTimeout> | undefined

async function flush() {
  timer = undefined
  const links = [...queue].slice(0, BATCH)
  for (const link of links) queue.delete(link)
  if (queue.size) timer = setTimeout(flush)
  try {
    const { data } = await client.references.resolveReferences({ links })
    for (const link of links) found.set(link, data.find((r) => r.link === link) ?? null)
  } catch {
    // The links are shown as they are.
  }
}

/** The title and the stage of the record of this site which the link refers to, looked up together with the other links on the page. */
export function useReference(url: () => string) {
  const auth = useAuthStore()
  // The visitors of a public share can not look them up.
  const link = computed(() => (auth.user && isReference(url()) ? url() : ''))
  watch(
    link,
    (value) => {
      if (!value || Date.now() - (checked.get(value) ?? 0) < FRESH) return
      checked.set(value, Date.now())
      queue.add(value)
      timer ??= setTimeout(flush, 20)
    },
    { immediate: true },
  )
  return computed(() => found.get(link.value) ?? null)
}
