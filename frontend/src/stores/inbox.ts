import { Button, Notification } from '@arco-design/web-vue'
import { defineStore } from 'pinia'
import { h, ref, shallowRef, watch } from 'vue'

import { inboxApi, type InboxMessage, type InboxNotice, type InboxRecord } from '@/api/inbox'
import { ServerSocket } from '@/collab/socket'
import { t } from '@/i18n'
import router from '@/router'
import { useAuthStore } from '@/stores/auth'
import { reasonText } from '@/utils/inbox'

/** Identifies the record among the ones of all the tables, which may have the same UIDs. */
export const keyOf = (record: InboxRecord) => `${record.tableUID}/${record.recordUID}`

/** The records of all the projects the signed-in user is told of, which are followed over a connection of their own. */
export const useInboxStore = defineStore('inbox', () => {
  const auth = useAuthStore()
  /** Number of the records in the inbox. */
  const count = ref(0)
  /** Keys of the records with anything that is done once they are opened. */
  const unread = shallowRef<ReadonlySet<string>>(new Set())
  /** Grows with every change, for the drawer to read the inbox again. */
  const version = ref(0)
  /** Whether the drawer with the notifications is open. */
  const drawer = ref(false)
  /** The record open in front of the user, what is new there is read at once. */
  const viewing = shallowRef<InboxRecord | null>(null)

  const visible = ref(document.visibilityState === 'visible')
  document.addEventListener('visibilitychange', () => (visible.value = document.visibilityState === 'visible'))

  let socket: ServerSocket | null = null
  let reading = false
  let stale = false

  /** Reads the count again, once more after the current reading if it changes meanwhile. */
  async function refresh() {
    stale = true
    if (reading) return
    reading = true
    try {
      while (stale) {
        stale = false
        const userId = auth.user?.id
        if (!userId) return
        const inbox = await inboxApi.count()
        if (userId !== auth.user?.id) continue
        count.value = inbox.count
        unread.value = new Set(inbox.unread.map(keyOf))
        version.value++
      }
    } catch {
      // It is read again with the next change or reconnection.
    } finally {
      reading = false
    }
  }

  /** Takes the record out of the inbox, or only what needs no action if read. Without a record it is everything which needs no action. */
  async function done(record?: InboxRecord, read = false) {
    await inboxApi.done(record, read)
    await refresh()
  }

  function open(record: InboxNotice | (InboxRecord & { projectUID: string })) {
    void router.push({ name: 'base', params: { projectUID: record.projectUID, tableUID: record.tableUID }, query: { record: record.recordUID } })
  }

  function onMessage({ notices = [], more = 0 }: InboxMessage) {
    void refresh()
    // Nobody would see them on a hidden page, and the drawer and the record itself show what is new.
    if (!visible.value || drawer.value) return
    for (const notice of notices) if (!viewing.value || keyOf(viewing.value) !== keyOf(notice)) show(notice, more)
  }

  function show(notice: InboxNotice, more: number) {
    const id = `inbox-${keyOf(notice)}-${notice.type}`
    Notification.info({
      id,
      title: reasonText(notice.type, notice.actor),
      content: () => h('div', { style: { display: 'grid', gap: '2px', lineHeight: '20px', overflowWrap: 'anywhere' } }, [
        h('strong', notice.title),
        notice.text && h('span', notice.text),
        more > 0 && h('span', t('inbox.more', { n: more })),
      ]),
      closable: true,
      duration: 8000,
      footer: () => h(Button, {
        type: 'primary',
        size: 'mini',
        onClick: () => {
          Notification.remove(id)
          if (!more) open(notice)
          else if (router.currentRoute.value.meta.inbox) drawer.value = true
          else void router.push({ name: 'inbox' })
        },
      }, () => t('inbox.view')),
    })
  }

  watch(() => auth.user?.id, (id) => {
    socket?.close()
    socket = null
    count.value = 0
    unread.value = new Set()
    if (!id) {
      drawer.value = false
      return
    }
    socket = new ServerSocket('/inbox/ws')
    // The changes missed while offline are not replayed.
    socket.on('open', () => void refresh())
    socket.on<InboxMessage>('INBOX', onMessage)
    socket.connect()
  }, { immediate: true })

  watch(drawer, (open) => {
    // The drawer tells the same, and would be covered.
    if (open) Notification.clear()
  })

  watch([viewing, visible, unread], () => {
    const record = viewing.value
    if (record && visible.value && unread.value.has(keyOf(record))) void done(record, true).catch(() => undefined)
  })

  // Only the pages with the button of the inbox have the drawer, the link in the emails opens it on the home page.
  watch(router.currentRoute, (route) => {
    if (!route.meta.inbox) drawer.value = false
    else if (route.name === 'inbox') {
      drawer.value = true
      void router.replace({ name: 'home' })
    }
  }, { immediate: true })

  return { count, unread, version, drawer, viewing, refresh, done, open }
})
