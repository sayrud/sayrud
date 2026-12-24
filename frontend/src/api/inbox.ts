import type { InboxReason, InboxRecord } from './api'
import { client } from './client'

export type { InboxItem, InboxReason, InboxRecord, InboxResp } from './api'

/** Why the user is told of a record, the same as db.NotificationType of the backend. */
export type NotificationType = InboxReason['type']

/** A new notification as the texts to show at once, the same as collab.inboxNotice of the backend. */
export interface InboxNotice extends InboxRecord {
  type: NotificationType
  projectUID: string
  title: string
  /** Name of who caused it, empty if it is the server. */
  actor: string
  text?: string
}

/** Data of the INBOX WebSocket message, the same as collab.inboxData of the backend. */
export interface InboxMessage {
  notices?: InboxNotice[]
  /** Number of the new notifications besides the notices. */
  more?: number
}

export const inboxApi = {
  /** Lists the records in the inbox, or the ones taken out if done. */
  list: async (query: { done?: boolean; limit: number; offset?: number }) => (await client.inbox.listInbox(query)).data,
  count: async () => (await client.inbox.countInbox()).data,
  /** Takes the record out of the inbox, only what needs no action if read. Without a record it is everything which needs no action. */
  done: async (record?: InboxRecord, read = false) => {
    await client.inbox.doneInbox({ tableUID: record?.tableUID, recordUID: record?.recordUID, read })
  },
}
