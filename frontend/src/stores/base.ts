import { Message, Modal } from '@arco-design/web-vue'
import { defineStore } from 'pinia'
import { computed, reactive, ref, shallowRef, watch } from 'vue'

import type { RequestRecord } from '@/api/api'
import { createSyncApi, importsApi, membersApi, projectsApi, recordsApi, syncApi, tablesApi, type ImportState } from '@/api/bitable'
import { ApiError } from '@/api/client'
import { commentsApi } from '@/api/comments'
import { sharesApi } from '@/api/share'
import {
  shortcutsApi,
  type FieldShortcutManifest,
  type ShortcutJob,
  type ShortcutJobsMessage,
  type ShortcutRunScope,
} from '@/api/shortcut'
import { i18n, t } from '@/i18n'
import { ProjectSocket } from '@/collab/socket'
import { TableSync } from '@/collab/tableSync'
import type { Action, Member, Operation } from '@/collab/types'
import { useAuthStore } from '@/stores/auth'
import { useInboxStore } from '@/stores/inbox'
import { useProjectWorkflowsStore } from '@/stores/projectWorkflows'
import type {
  CellValue,
  FieldMetadata,
  FieldShortcut,
  FieldRole,
  FieldType,
  FormulaMetadata,
  Project,
  ProjectRole,
  RecordData,
  RecordRequest,
  SelectOption,
  SLField,
  SLRecord,
  SLTable,
  SLView,
  ViewConfig,
  ViewType,
  WriterKind,
} from '@/types/bitable'
import type { CommentChange } from '@/utils/comments'
import { addResolved, directory, resetDirectory, setMembers, unresolvedIds } from '@/utils/directory'
import { filterConditions, joinConditions, queryRecords, TableContext } from '@/utils/engine'
import { defaultMetadata, isKanbanGroupField, isReadOnlyField } from '@/utils/fieldTypes'
import { defaultValueOf, isEmptyValue } from '@/utils/format'
import { compileFormula } from '@/utils/formula'
import { newFieldUID, newOptionUID, newRecordUID, newViewUID, uuid } from '@/utils/id'
import { linkedTables, newLinkedTable, recordUIDs, relationOf } from '@/utils/linkedTables'
import { recordTitle } from '@/utils/recordTitle'
import { blankTable, type TableContent } from '@/utils/tableTemplates'
import { taskProblems as problemsOf, type TaskProblemKey } from '@/utils/taskHealth'
import { isLockedField, lockedHint } from '@/utils/writers'
import { ROLE_LABELS, roleAtLeast } from '@/utils/role'
import type { Appearance } from '@/utils/appearance'
import { defaultViewConfig, viewTypeInfo } from '@/utils/view'

export interface CreateFieldInput {
  label: string
  type: FieldType
  metadata: FieldMetadata
  shortcut?: FieldShortcut
  /** Kinds of the writers who can change the values, undefined for everyone. */
  writers?: WriterKind[]
  role?: FieldRole
}

export interface UpdateFieldInput {
  /** New title, undefined keeps it. */
  label?: string
  /** New type, the values are converted, undefined keeps it. */
  type?: FieldType
  /** New type-specific configuration, undefined keeps it. */
  metadata?: FieldMetadata
  /** Undefined keeps the shortcut, null removes it. */
  shortcut?: FieldShortcut | null
  /** New kinds of the writers, all of them remove the restriction, undefined keeps them. */
  writers?: WriterKind[]
}

/** An import running on the server, polled until it finishes. */
export interface TrackedImport {
  state: ImportState
  /** Name of the target table, shown in the notifications. */
  tableName: string
  /** The dialog shows the progress, otherwise the result is notified by a message. */
  watched: boolean
}

const IMPORT_POLL_INTERVAL = 800

interface HistoryEntry {
  label: string
  undo: Operation[]
  redo: Operation[]
}

export interface FieldEditorState {
  mode: 'create' | 'edit'
  fieldUID?: string
  /** Index to insert the new field at, the field is appended if empty. */
  insertIndex?: number
  /** Default type of the new field. */
  type?: FieldType
  anchor: { x: number; y: number; width?: number; height?: number }
  /** Called after creating, e.g. the kanban view uses the new field for grouping. */
  onCreated?: (field: SLField) => void
}

function toastError(e: unknown) {
  Message.error(e instanceof Error ? e.message : String(e))
}

function cleanData(data: RecordData): RecordData {
  const out: RecordData = {}
  for (const [k, v] of Object.entries(data)) {
    if (isEmptyValue(v) || v === false) continue
    out[k] = v
  }
  return out
}

const op = (command: string, actions: Action[]): Operation => ({ command, actions })

/** Returns the view config without the settings no longer applicable after deleting the field or changing its type, or null if unchanged.
 * The view config is maintained by the frontend, so the client making the change submits it as well. */
function cleanViewConfig(config: ViewConfig, fieldUID: string, mode: 'delete' | FieldType): ViewConfig | null {
  const c: ViewConfig = JSON.parse(JSON.stringify(config))
  const drop = <T extends { fieldUID: string }>(list: T[]) => list.filter((x) => x.fieldUID !== fieldUID)
  // The alternatives of a dropped condition stay.
  c.filter = c.filter.flatMap((f) => joinConditions(drop(filterConditions(f))) ?? [])
  delete c.summary[fieldUID]
  if (mode === 'delete' || mode === 'formula' || mode === 'attachment') {
    c.sort = drop(c.sort)
    c.group = drop(c.group)
  }
  if (mode === 'delete') {
    c.hiddenFields = c.hiddenFields.filter((x) => x !== fieldUID)
    delete c.fieldWidths[fieldUID]
    if (c.form) c.form.fields = c.form.fields.filter((x) => x.fieldUID !== fieldUID)
  }
  if (c.kanbanFieldUID === fieldUID && mode !== 'single_select' && mode !== 'member') c.kanbanFieldUID = undefined
  return JSON.stringify(c) === JSON.stringify(config) ? null : c
}

export const useBaseStore = defineStore('base', () => {
  const auth = useAuthStore()
  const inbox = useInboxStore()
  const identity = computed(() => auth.identity)
  const project = ref<Project | null>(null)
  const shareToken = ref('')
  const sharedRootTableUID = ref('')
  const sharedAccessError = shallowRef<ApiError | null>(null)
  const sharedAccessChanged = ref(0)
  const isPublic = computed(() => !!shareToken.value)
  /** Reason the current user can not access the project, e.g. it is removed from the collaborators. */
  const accessDenied = ref<string | null>(null)
  const tableList = ref<SLTable[]>([])
  const activeTableUID = ref('')
  const activeViewUID = ref('')
  const loadingProject = ref(false)
  const switchingTable = ref(false)

  const socket = shallowRef<ProjectSocket | null>(null)
  const members = ref<Member[]>([])
  const activeSync = shallowRef<TableSync | null>(null)
  const syncs = new Map<string, TableSync>()
  let projectOffs: (() => void)[] = []
  let tableListVersion = 0

  const undoStack = ref<HistoryEntry[]>([])
  const redoStack = ref<HistoryEntry[]>([])

  /** The record shown in full, with the comments in front if asked. */
  const expandedRecord = ref<{ uid: string; list: string[]; comments?: boolean } | null>(null)
  /** A record to open in another table, the page switches to the table and the record is expanded once the table is loaded. */
  const recordRequest = ref<{ tableUID: string; recordUID: string; comments?: boolean } | null>(null)
  const fieldEditor = ref<FieldEditorState | null>(null)
  /** Records checked by the checkboxes in the grid view. */
  const selectedRecords = ref<string[]>([])
  const search = reactive({ term: '', index: 0, total: 0 })
  /** Requests the toolbar to open a panel, e.g. from the header menu. */
  const toolbarRequest = ref<{ panel: 'filter' | 'sort' | 'group' | 'fields'; fieldUID?: string } | null>(null)
  /** Field shortcuts available in the project. */
  const shortcutCatalog = ref<FieldShortcutManifest[]>([])
  /** Cells of the current table being generated by the field shortcuts or failed, keyed by `recordUID:fieldUID`. */
  const shortcutJobs = shallowRef(new Map<string, ShortcutJob>())
  /** Imports started in this page keyed by import UID. */
  const imports = shallowRef<Record<string, TrackedImport>>({})
  let shortcutJobsVersion = 0

  watch(i18n.global.locale, () => {
    if (isPublic.value) return
    void loadShortcutJobs()
    socket.value?.reconnect()
  })

  watch([activeTableUID, activeViewUID], () => {
    selectedRecords.value = []
    search.index = 0
  })

  const pid = () => project.value!.uid

  // ---- Permissions ----

  const role = computed<ProjectRole | null>(() => project.value?.role ?? null)
  const canEdit = computed(() => !isPublic.value && roleAtLeast(role.value, 'editor'))
  const canManage = computed(() => !isPublic.value && roleAtLeast(role.value, 'manager'))
  /** View settings changed by a viewer, they are only applied locally and never submitted. */
  const localViewConfigs = ref<Record<string, ViewConfig>>({})
  let deniedToastAt = 0
  let localConfigTipShown = false

  /** Tells the user who fills the locked field. */
  function tellLocked(field: SLField) {
    Message.info({ id: 'field-locked', content: lockedHint(field), duration: 2000 })
  }

  /** Returns whether the user can edit, and tells the user otherwise. */
  function ensureEditable(): boolean {
    if (canEdit.value) return true
    if (Date.now() - deniedToastAt > 2000) {
      deniedToastAt = Date.now()
      Message.warning(t('base.viewOnly'))
    }
    return false
  }

  const fields = computed<SLField[]>(() => activeSync.value?.fields.value ?? [])
  const records = computed<SLRecord[]>(() => activeSync.value?.records.value ?? [])
  const views = computed<SLView[]>(() => {
    let list = activeSync.value?.views.value ?? []
    // Tables without saved views still have a local read-only grid.
    if (isPublic.value && activeTableUID.value && !list.length) {
      list = [{ uid: 'public-grid', tableUID: activeTableUID.value, name: viewTypeInfo('grid').defaultName, type: 'grid', config: defaultViewConfig(), position: 0 }]
    }
    if (canEdit.value) return list
    return list.map((v) => (localViewConfigs.value[v.uid] ? { ...v, config: localViewConfigs.value[v.uid]! } : v))
  })
  const loadingTable = computed(() => switchingTable.value || !!activeSync.value?.loading.value)
  const activeTable = computed(() => tableList.value.find((t) => t.uid === activeTableUID.value) ?? null)
  const activeView = computed(() => views.value.find((v) => v.uid === activeViewUID.value) ?? null)
  /** Increases every minute while a formula of the table reads the current time. */
  const clock = ref(0)
  watch(
    () => fields.value.some((f) => f.type === 'formula' && compileFormula((f.metadata as FormulaMetadata).exp).readsClock),
    (reads, _previous, onCleanup) => {
      if (!reads) return
      const timer = setInterval(() => clock.value++, 60_000)
      onCleanup(() => clearInterval(timer))
    },
    { immediate: true },
  )
  // The formulas and texts read the names of the directory, the linked records and the time, so the context is recreated when they change.
  const ctx = computed(() => (void linkedTables.value, void clock.value, new TableContext(fields.value, directory.value.currentUserId)))
  const primaryField = computed(() => fields.value[0] ?? null)
  const recordMap = computed(() => new Map(records.value.map((r) => [r.uid, r])))

  // ---- Task health ----

  /** What is wrong with the agent tasks of the table along with the numbers of the tasks, empty if all is well. */
  const taskProblems = computed(() =>
    (hasTasks.value ? problemsOf(fields.value) : [])
      .map((problem) => ({ ...problem, count: queryRecords(ctx.value, records.value, { filter: problem.filter }).length }))
      .filter((problem) => problem.count),
  )
  /** Whether the records of the table are agent tasks. */
  const hasTasks = computed(() => !isPublic.value && problemsOf(fields.value).length > 0)
  const focusedKey = ref<TaskProblemKey | null>(null)
  /** The problem whose tasks are shown instead of the ones which the view filters. The view stays as it is, so the others do not see it. */
  const focusedProblem = computed(() => taskProblems.value.find((problem) => problem.key === focusedKey.value) ?? null)

  function focusProblem(key: TaskProblemKey | null) {
    focusedKey.value = key
  }
  watch([activeTableUID, activeViewUID], () => focusProblem(null))

  // ---- Linked tables ----

  /** Tables linked by the relation fields of the current table, the ones out of the share are not accessible. */
  const linkedTableUIDs = computed(() =>
    [...new Set(fields.value.filter((f) => f.type === 'relation').map((f) => relationOf(f).tableUID))].filter((uid) => tableList.value.some((table) => table.uid === uid)),
  )
  /** Syncs of the linked tables, they are kept along with the current one, which may be linked by itself. */
  const linkedSyncs = shallowRef(new Map<string, TableSync>())

  watch(linkedTableUIDs, async (uids, previous) => {
    if (uids.join() === previous.join()) return
    linkedSyncs.value = new Map([...linkedSyncs.value].filter(([uid]) => uids.includes(uid)))
    for (const uid of previous) if (!uids.includes(uid)) releaseSync(uid)
    await Promise.all(
      uids.filter((uid) => !linkedSyncs.value.has(uid)).map(async (uid) => {
        try {
          const sync = await ensureSync(uid)
          if (syncs.get(uid) === sync && linkedTableUIDs.value.includes(uid)) linkedSyncs.value = new Map(linkedSyncs.value).set(uid, sync)
          else releaseSync(uid)
        } catch {
          // The links are shown without titles, e.g. the table has just been deleted.
        }
      }),
    )
  })

  watch(
    () => ({
      directory: directory.value,
      tables: [...linkedSyncs.value].map(([uid, sync]) => ({ uid, fields: sync.fields.value, records: sync.records.value })),
    }),
    (next, previous) => {
      const current = linkedTables.value
      linkedTables.value = new Map(next.tables.map(({ uid, fields, records }) => {
        const known = current.get(uid)
        // The titles may be the names of the members.
        if (known?.fields === fields && known.records === records && next.directory === previous.directory) return [uid, known]
        const context = new TableContext(fields, next.directory.currentUserId)
        return [uid, newLinkedTable(uid, fields, records, (record) => recordTitle(context, record))]
      }))
    },
    // The cells read the linked records in the same tick as the values linking to them.
    { flush: 'sync' },
  )

  // ---- Collaboration ----

  const connection = computed(() => socket.value?.status.value ?? 'closed')
  const pendingCount = computed(() => activeSync.value?.pendingCount.value ?? 0)
  const refreshing = computed(() => !!activeSync.value?.refreshing.value)
  const myClientId = computed(() => socket.value?.clientId.value ?? '')
  /** Connections of the same browser are merged. */
  const onlineMembers = computed(() => {
    const seen = new Map<string, Member>()
    for (const m of members.value) if (!seen.has(m.memberId)) seen.set(m.memberId, m)
    return [...seen.values()]
  })
  /** Cells focused by the other collaborators in the current table, keyed by `recordUID:fieldUID`. */
  const peerCells = computed(() => {
    const map = new Map<string, Member[]>()
    for (const m of members.value) {
      if (m.clientId === myClientId.value || m.tableUID !== activeTableUID.value || !m.recordUID) continue
      const key = `${m.recordUID}:${m.fieldUID ?? ''}`
      map.set(key, [...(map.get(key) ?? []), m])
    }
    return map
  })

  const presence = { recordUID: '', fieldUID: '' }
  let presenceTimer: ReturnType<typeof setTimeout> | undefined

  function sendPresence() {
    clearTimeout(presenceTimer)
    presenceTimer = setTimeout(() => {
      socket.value?.send('PRESENCE', {
        tableUID: activeTableUID.value,
        viewUID: activeViewUID.value,
        recordUID: expandedRecord.value?.uid ?? presence.recordUID,
        fieldUID: expandedRecord.value ? '' : presence.fieldUID,
      })
    }, 120)
  }

  /** Broadcasts the focused cell of the grid to the other collaborators. */
  function setCellPresence(recordUID: string, fieldUID: string) {
    if (presence.recordUID === recordUID && presence.fieldUID === fieldUID) return
    presence.recordUID = recordUID
    presence.fieldUID = fieldUID
    sendPresence()
  }

  watch([activeTableUID, activeViewUID, () => expandedRecord.value?.uid], () => {
    presence.recordUID = ''
    presence.fieldUID = ''
    sendPresence()
  })

  // ---- Directory ----

  /** Loads the members of the project, the candidates of the member fields, and returns them with their roles. */
  async function loadMembers() {
    if (!project.value || isPublic.value) return []
    const projectUID = pid()
    try {
      const list = await membersApi.list(projectUID)
      if (project.value?.uid === projectUID) setMembers(list.map((m) => m.user))
      return list
    } catch {
      // The names are resolved from the values on demand.
      return []
    }
  }

  const resolvingUsers = new Set<number>()
  const resolvingWorkflows = new Set<number>()
  /** Resolves the users and workflows of the current records unknown to the directory. */
  async function resolveDirectory() {
    const ids = unresolvedIds(fields.value, records.value)
    await resolveWriters(ids.userIds, ids.workflowIds)
  }

  /** Resolves the users and workflows unknown to the directory, e.g. the authors of the comments and the writers of the history. */
  async function resolveWriters(users: number[], workflows: number[]) {
    const sync = activeSync.value
    if (!project.value || !sync) return
    const projectUID = pid()
    const s = directory.value
    const userIds = [...new Set(users)].filter((id) => id > 0 && !s.users.has(id) && !s.missingUsers.has(id) && !resolvingUsers.has(id)).slice(0, 1000)
    const workflowIds = [...new Set(workflows)].filter((id) => id > 0 && !s.workflows.has(id) && !s.missingWorkflows.has(id) && !resolvingWorkflows.has(id)).slice(0, 1000)
    if (!userIds.length && !workflowIds.length) return
    userIds.forEach((id) => resolvingUsers.add(id))
    workflowIds.forEach((id) => resolvingWorkflows.add(id))
    try {
      const resolved = await (shareToken.value ? createSyncApi(shareToken.value) : syncApi).resolveMembers(projectUID, sync.tableUID, userIds, workflowIds)
      if (project.value?.uid === projectUID) addResolved(resolved.users, resolved.workflows, userIds, workflowIds)
    } catch {
      // Unknown users are shown without names, they are resolved again with the next change.
    } finally {
      userIds.forEach((id) => resolvingUsers.delete(id))
      workflowIds.forEach((id) => resolvingWorkflows.delete(id))
    }
  }
  let resolveTimer: ReturnType<typeof setTimeout> | undefined
  watch([records, fields], () => {
    clearTimeout(resolveTimer)
    resolveTimer = setTimeout(() => void resolveDirectory(), 50)
  })

  // ---- Comments ----

  const commentListeners = new Set<(change: CommentChange) => void>()
  /** Increases after reconnecting, the comments missed while offline are not replayed and the open ones are reloaded. */
  const commentsVersion = ref(0)

  /** Listens to the comment changes of the subscribed tables, it returns the function to stop. */
  function onCommentChange(listener: (change: CommentChange) => void) {
    commentListeners.add(listener)
    return () => commentListeners.delete(listener)
  }

  function onCommentChanged(change: CommentChange) {
    syncs.get(change.tableUID)?.setComments(change.recordUID, { count: change.commentCount, attention: change.attention })
    for (const listener of commentListeners) listener(change)
  }

  /** Reads again the comment counts, the pending questions and the requests of the table after resubscribing, as the changes missed while offline are not replayed. */
  async function reloadMarks(tableUID: string) {
    const sync = syncs.get(tableUID)
    if (!sync || !project.value) return
    const projectUID = pid()
    try {
      await sync.reloadMarks(() => commentsApi.counts(projectUID, tableUID))
    } catch {
      // They are read again after the next reconnection.
    }
  }

  /** Asks the writer of the field for an action, or for another value. The record itself is not changed, it shows the request once the server announces it. */
  async function requestRecord(recordUID: string, request: RequestRecord) {
    try {
      await recordsApi.request(pid(), activeTableUID.value, recordUID, request, uuid())
    } catch (e) {
      toastError(e)
    }
  }

  /** Expands the record, switching to its table first if needed. */
  function openRecord(tableUID: string, recordUID: string, comments = false) {
    if (tableUID === activeTableUID.value) {
      recordRequest.value = null
      expandRecord(recordUID, [recordUID], comments)
    } else recordRequest.value = { tableUID, recordUID, comments }
  }

  // ---- Projects / tables ----

  async function refreshTables() {
    if (!project.value) return

    const projectUID = pid()
    const connection = socket.value
    const version = ++tableListVersion

    try {
      const list = await tablesApi.list(projectUID)

      if (version === tableListVersion && project.value?.uid === projectUID && socket.value === connection) tableList.value = list.tables
    } catch (e) {
      if (version === tableListVersion && project.value?.uid === projectUID && socket.value === connection) toastError(e)
    }
  }

  async function refreshNavigation() {
    const projectUID = project.value?.uid
    if (!projectUID) return

    await Promise.all([
      refreshTables(),
      canEdit.value ? useProjectWorkflowsStore().load(projectUID) : Promise.resolve(),
    ])
  }

  function closeProject() {
    clearTimeout(resolveTimer)
    projectOffs.forEach((off) => off())
    projectOffs = []
    for (const sync of syncs.values()) sync.dispose()
    syncs.clear()
    linkedSyncs.value = new Map()
    activeSync.value = null
    socket.value?.close()
    socket.value = null
    members.value = []
    activeTableUID.value = ''
    activeViewUID.value = ''
    shortcutCatalog.value = []
    shortcutJobsVersion++
    shortcutJobs.value = new Map()
    expandedRecord.value = null
    recordRequest.value = null
    imports.value = {}
    localViewConfigs.value = {}
    localConfigTipShown = false
    accessDenied.value = null
    project.value = null
    tableList.value = []
    shareToken.value = ''
    sharedRootTableUID.value = ''
    sharedAccessError.value = null
    switchingTable.value = false
  }

  /** Applies the role changed by a manager: reloads the project, or stops collaborating if removed. */
  async function onPermissionChanged(data: { projectUID: string; role: ProjectRole | '' }) {
    if (!project.value || data.projectUID !== project.value.uid) return
    if (!data.role) {
      socket.value?.close()
      accessDenied.value = t('base.removed')
      return
    }
    try {
      project.value = await projectsApi.get(project.value.uid)
    } catch (e) {
      toastError(e)
      return
    }
    void loadMembers()
    if (canEdit.value) localViewConfigs.value = {}
    Message.info(t('base.roleChanged', { role: ROLE_LABELS[data.role] }))
  }

  async function openProject(projectUID: string) {
    if (!isPublic.value && project.value?.uid === projectUID && socket.value) return
    closeProject()
    resetDirectory(auth.user?.id ?? 0)
    loadingProject.value = true
    try {
      const [p, t] = await Promise.all([projectsApi.get(projectUID), tablesApi.list(projectUID)])
      project.value = p
      tableList.value = t.tables
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) accessDenied.value = e.message
      throw e
    } finally {
      loadingProject.value = false
    }

    const s = new ProjectSocket(projectUID)
    projectOffs = [
      s.on<{ projectUID: string; role: ProjectRole | '' }>('PERMISSION_CHANGED', (data) => void onPermissionChanged(data)),
      s.on<{ members: Member[] }>('MEMBERS', (data) => {
        members.value = data.members
      }),
      s.on('open', sendPresence),
      // The job changes are not replayed after reconnecting.
      s.on('open', () => void loadShortcutJobs()),
      // Navigation notifications are not replayed after reconnecting.
      s.on('open', () => void refreshNavigation()),
      // Recover job notifications lost while an otherwise healthy socket stayed open.
      s.on('PONG', () => void loadShortcutJobs()),
      s.on<ShortcutJobsMessage>('SHORTCUT_JOBS', onShortcutJobs),
      s.on<CommentChange>('COMMENT_CHANGED', onCommentChanged),
      s.on<{ tableUID: string; recordUID: string; request?: RecordRequest }>('REQUEST_CHANGED', (data) => syncs.get(data.tableUID)?.setRequest(data.recordUID, data.request)),
      s.on('open', () => commentsVersion.value++),
      s.on('TABLES_CHANGED', () => void refreshTables()),
      s.on('NAVIGATION_CHANGED', () => void refreshNavigation()),
      s.on('PROJECT_CHANGED', async () => {
        try {
          const updated = await projectsApi.get(projectUID)

          if (socket.value === s && project.value?.uid === projectUID) project.value = updated
        } catch {
          if (socket.value !== s || project.value?.uid !== projectUID) return

          project.value = null
          Message.warning(t('base.projectDeleted'))
        }
      }),
    ]
    socket.value = s
    s.connect()
    void loadShortcutCatalog()
    void loadMembers()
  }

  function onSharedReadError(error: unknown) {
    if (!(error instanceof ApiError) || ![401, 404].includes(error.status)) return
    closeProject()
    sharedAccessError.value = error
  }

  /** Public viewers use the same collaboration connection and table state as project viewers. */
  async function openSharedProject(token: string, reload = false) {
    if (shareToken.value === token && project.value && !reload) return
    closeProject()
    resetDirectory()
    shareToken.value = token
    loadingProject.value = true
    try {
      const shared = await sharesApi.open(token)
      if (shareToken.value !== token) return
      project.value = shared.project
      tableList.value = shared.tables
      sharedRootTableUID.value = shared.tableUID
    } finally {
      if (shareToken.value === token) loadingProject.value = false
    }

    const s = new ProjectSocket(pid(), token)
    const refreshShared = async () => {
      try {
        const shared = await sharesApi.open(token)
        if (socket.value !== s) return
        project.value = shared.project
        tableList.value = shared.tables
        sharedRootTableUID.value = shared.tableUID
      } catch (error) {
        if (socket.value === s) onSharedReadError(error)
      }
    }
    projectOffs = [
      s.on<{ members: Member[] }>('MEMBERS', (data) => { members.value = data.members }),
      s.on('open', sendPresence),
      s.on('open', () => void refreshShared()),
      s.on('close', () => void refreshShared()),
      s.on('TABLES_CHANGED', () => void refreshShared()),
      s.on('NAVIGATION_CHANGED', () => void refreshShared()),
      s.on('PROJECT_CHANGED', () => void refreshShared()),
      s.on('SHARE_CHANGED', () => {
        if (socket.value !== s) return
        closeProject()
        sharedAccessChanged.value++
      }),
    ]
    socket.value = s
    s.connect()
  }

  async function renameProject(name: string) {
    if (!project.value || !name.trim() || name === project.value.name || !ensureEditable()) return
    try {
      await projectsApi.update(pid(), name.trim())
      project.value = { ...project.value, name: name.trim() }
    } catch (e) {
      toastError(e)
    }
  }

  async function setProjectAppearance(appearance: Appearance) {
    if (!project.value || !ensureEditable()) return

    const projectUID = pid()
    await projectsApi.update(projectUID, appearance)

    if (project.value?.uid === projectUID) project.value = { ...project.value, ...appearance }
  }

  /** Returns the sync of the table once it is loaded, creating it if absent. It is dropped if that fails, for the next call to try again. */
  async function ensureSync(tableUID: string): Promise<TableSync> {
    let sync = syncs.get(tableUID)
    if (!sync) {
      const token = shareToken.value
      sync = new TableSync(socket.value!, pid(), tableUID, {
        onReject: (msg) => Message.error(t('base.syncFailed', { msg })),
        ...(auth.user && !token ? { actor: { userId: auth.user.id } } : {}),
        ...(token ? {
          readOnly: true,
          onReadError: onSharedReadError,
        } : {
          // The public shares never show comments.
          onResubscribed: () => void reloadMarks(tableUID),
        }),
      }, token ? createSyncApi(token) : undefined)
      syncs.set(tableUID, sync)
    }
    try {
      await sync.start()
    } catch (e) {
      if (syncs.get(tableUID) === sync) {
        syncs.delete(tableUID)
        sync.dispose()
      }
      throw e
    }
    return sync
  }

  /** Disposes the sync of a table neither current nor linked by the current one, after all its local changes are acknowledged. */
  function releaseSync(tableUID: string) {
    const sync = syncs.get(tableUID)
    const used = () => tableUID === activeTableUID.value || linkedTableUIDs.value.includes(tableUID)
    if (!sync || used()) return
    const dispose = () => {
      if (used() || syncs.get(tableUID) !== sync) return
      sync.dispose()
      syncs.delete(tableUID)
    }
    if (sync.idle) {
      dispose()
      return
    }
    const stop = watch(sync.pendingCount, (n) => {
      if (n === 0) {
        stop()
        dispose()
      }
    })
  }

  /** Resolves once the local changes of the table are acknowledged, e.g. before the server reads the fields of a new table. Rejects like TableSync.saved. */
  async function tableSaved(tableUID: string) {
    await syncs.get(tableUID)?.saved()
  }

  function submit(operations: Operation[], sync = activeSync.value) {
    if (!ensureEditable()) return
    sync?.submit(operations)
  }

  async function openTable(tableUID: string, viewUID?: string) {
    if (isPublic.value && !tableList.value.some((table) => table.uid === tableUID)) throw new ApiError(404, t('base.tableDeleted'))

    if (activeTableUID.value !== tableUID) {
      const prev = activeTableUID.value
      shortcutJobsVersion++
      activeTableUID.value = tableUID
      undoStack.value = []
      redoStack.value = []
      expandedRecord.value = null
      switchingTable.value = true
      try {
        const sync = await ensureSync(tableUID)
        if (activeTableUID.value !== tableUID) return
        activeSync.value = sync
        if (!sync.views.value.length && canEdit.value) {
          submit([op('AddView', [{ action: 'view.add', viewUID: newViewUID(), view: { name: viewTypeInfo('grid').defaultName, type: 'grid', config: defaultViewConfig() as unknown as Record<string, unknown> } }])])
        }
      } finally {
        switchingTable.value = false
      }
      if (prev) releaseSync(prev)
      if (!isPublic.value) void loadShortcutJobs()
    }
    activeViewUID.value = views.value.find((v) => v.uid === viewUID)?.uid ?? views.value[0]?.uid ?? ''
    if (recordRequest.value?.tableUID === tableUID) {
      const { recordUID, comments } = recordRequest.value
      expandRecord(recordUID, [recordUID], comments)
      recordRequest.value = null
    }
  }

  function addFieldAction(field: CreateFieldInput, index?: number, uid = newFieldUID(), keepValues = false): Action {
    return {
      action: 'field.add',
      fieldUID: uid,
      index,
      field: { label: field.label, type: field.type, metadata: field.metadata as unknown as Record<string, unknown>, shortcut: field.shortcut, writers: field.writers, role: field.role },
      ...(keepValues && { keepValues }),
    }
  }

  function addViewAction(name: string, type: ViewType, config: ViewConfig, uid = newViewUID()): Action {
    return { action: 'view.add', viewUID: uid, view: { name, type, config: config as unknown as Record<string, unknown> } }
  }

  /** Creates a table with the fields and the views of the template, the blank table by default. */
  async function createTable(name: string, content: TableContent = blankTable()) {
    if (!ensureEditable()) throw new Error(t('base.noEditPermission'))

    const table = await tablesApi.create(pid(), name)
    tableList.value = [...tableList.value.filter((item) => item.uid !== table.uid), table]

    const sync = await ensureSync(table.uid)
    submit(
      [
        op('AddTable', [
          ...content.fields.map(({ uid, ...field }) => addFieldAction(field, undefined, uid)),
          ...Array.from({ length: content.records ?? 0 }, (): Action => ({ action: 'record.add', recordUID: newRecordUID(), values: {} })),
          ...content.views.map((view) => addViewAction(view.name, view.type, view.config)),
        ]),
      ],
      sync,
    )
    releaseSync(table.uid)
    return table
  }

  async function renameTable(tableUID: string, name: string) {
    const n = name.trim()
    if (!n || !ensureEditable()) return
    try {
      await tablesApi.update(pid(), tableUID, n)
      tableList.value = tableList.value.map((t) => (t.uid === tableUID ? { ...t, name: n } : t))
    } catch (e) {
      toastError(e)
    }
  }

  async function deleteTable(tableUID: string) {
    if (!ensureEditable()) return
    await tablesApi.delete(pid(), tableUID)
    tableList.value = tableList.value.filter((t) => t.uid !== tableUID)
    syncs.get(tableUID)?.dispose()
    syncs.delete(tableUID)
    linkedSyncs.value = new Map([...linkedSyncs.value].filter(([uid]) => uid !== tableUID))
    if (activeTableUID.value === tableUID) {
      activeTableUID.value = ''
      activeSync.value = null
    }
  }

  /** Duplicates the fields, records and views of the table, rewriting the references to them in formulas and views. */
  async function duplicateTable(tableUID: string) {
    const src = tableList.value.find((t) => t.uid === tableUID)
    if (!src || !ensureEditable()) return

    // A table which is open or linked may still be loading.
    const data = syncs.has(tableUID) ? (await ensureSync(tableUID)).data : await syncApi.snapshot(pid(), tableUID)
    const table = await tablesApi.create(pid(), t('base.copyName', { name: src.name }))

    tableList.value = [...tableList.value.filter((item) => item.uid !== table.uid), table]

    const map = new Map(data.fields.map((f) => [f.uid, newFieldUID()]))
    const recordMap = new Map(data.records.map((r) => [r.uid, newRecordUID()]))
    const remap = (s: string) => s.replace(/fld[A-Za-z0-9]{7}/g, (m) => map.get(m) ?? m)
    const remapKeys = <T>(obj: Record<string, T>) => Object.fromEntries(Object.entries(obj).map(([k, v]) => [map.get(k) ?? k, v]))

    // The shortcuts may read the fields after them, so they are set after adding all the fields, and the copied values are kept.
    const shortcutActions: Action[] = data.fields
      .filter((f) => f.shortcut && shortcutManifest(f.shortcut.id))
      .map((f) => ({
        action: 'field.setShortcut',
        fieldUID: map.get(f.uid),
        shortcut: { ...f.shortcut!, inputs: Object.fromEntries(Object.entries(f.shortcut!.inputs).map(([k, v]) => [k, remap(v)])) },
        keepValues: true,
      }))

    // The relations of the copy are one-way, so the linked tables get no more fields. The links within the table lead to the copied records.
    const copyMetadata = (f: SLField): FieldMetadata => {
      if (f.type === 'formula') return { exp: remap((f.metadata as { exp: string }).exp) }
      if (f.type !== 'relation') return f.metadata
      const { tableUID: linked, multiple } = relationOf(f)
      return { tableUID: linked === tableUID ? table.uid : linked, multiple }
    }
    const selfRelations = data.fields.filter((f) => f.type === 'relation' && relationOf(f).tableUID === tableUID)
    const copyData = (r: SLRecord): RecordData => {
      const links = selfRelations.filter((f) => r.data[f.uid]).map((f) => [f.uid, recordUIDs(r.data[f.uid]).map((uid) => recordMap.get(uid) ?? uid)])
      return remapKeys({ ...r.data, ...Object.fromEntries(links) })
    }
    const actions: Action[] = [
      ...data.fields.map((f) => addFieldAction({ label: f.label, type: f.type, metadata: copyMetadata(f), writers: f.writers, role: f.role }, undefined, map.get(f.uid))),
      ...shortcutActions,
      ...data.records.map((r): Action => ({ action: 'record.add', recordUID: recordMap.get(r.uid), values: copyData(r) })),
      ...data.views.map((v) => {
        // The filters of the relations within the table name its records.
        const config = JSON.parse(remap(JSON.stringify(v.config)).replace(/rec[A-Za-z0-9]{11}/g, (m) => recordMap.get(m) ?? m)) as ViewConfig
        config.fieldWidths = remapKeys(v.config.fieldWidths)
        config.summary = remapKeys(v.config.summary)
        return addViewAction(v.name, v.type, config)
      }),
    ]
    const sync = await ensureSync(table.uid)
    submit([op('DuplicateTable', actions)], sync)
    releaseSync(table.uid)
    return table
  }

  // ---- Fields ----

  function fieldLabelError(label: string, fieldUID?: string): string | null {
    if (!label) return t('base.fieldTitleRequired')
    if (label === '_uid') return t('base.fieldUidReserved')
    if (fields.value.some((f) => f.label === label && f.uid !== fieldUID)) return t('base.fieldExists', { label })
    return null
  }

  async function createField(input: CreateFieldInput, insertIndex?: number) {
    const label = input.label.trim()
    const error = fieldLabelError(label)
    if (error) {
      Message.error(error)
      return null
    }
    const action = addFieldAction({ ...input, label }, insertIndex)
    submit([op('AddField', [action])])
    return fields.value.find((f) => f.uid === action.fieldUID) ?? null
  }

  async function updateField(fieldUID: string, input: UpdateFieldInput) {
    const old = fields.value.find((f) => f.uid === fieldUID)
    if (!old) return null
    const label = input.label?.trim()
    if (label !== undefined) {
      const error = fieldLabelError(label, fieldUID)
      if (error) {
        Message.error(error)
        return null
      }
    }

    const actions: Action[] = []
    const typeChanged = !!input.type && input.type !== old.type
    if (typeChanged) {
      // The values are converted by the server, which then notifies the clients to reload the fields and records by table.dirty.
      const metadata = input.metadata ?? defaultMetadata(input.type!)
      actions.push({ action: 'field.setType', fieldUID, field: { type: input.type, metadata: metadata as unknown as Record<string, unknown> } })
      if (label !== undefined) actions.push({ action: 'field.set', fieldUID, field: { label } })
      for (const v of views.value) {
        const config = cleanViewConfig(v.config, fieldUID, input.type!)
        if (config) actions.push({ action: 'view.set', viewUID: v.uid, view: { config: config as unknown as Record<string, unknown> } })
      }
    } else if (label !== undefined || input.metadata !== undefined) {
      actions.push({
        action: 'field.set',
        fieldUID,
        field: { label, metadata: input.metadata as unknown as Record<string, unknown> | undefined },
      })
    }
    const writers: Action[] = input.writers ? [{ action: 'field.set', fieldUID, field: { writers: input.writers } }] : []
    // The server validates the shortcut against the new type, so it is set after changing the type.
    const shortcut: Action[] =
      input.shortcut !== undefined && JSON.stringify(input.shortcut) !== JSON.stringify(old.shortcut ?? null)
        ? [{ action: 'field.setShortcut', fieldUID, ...(input.shortcut && { shortcut: input.shortcut }) }]
        : []
    // The people have to be among the writers as long as there is a shortcut.
    actions.push(...(input.shortcut ? [...writers, ...shortcut] : [...shortcut, ...writers]))
    submit([op(typeChanged ? 'SetFieldType' : 'SetFieldAttr', actions)])
    return fields.value.find((f) => f.uid === fieldUID) ?? null
  }

  async function moveField(fieldUID: string, toIndex: number) {
    submit([op('MoveField', [{ action: 'field.move', fieldUID, index: toIndex }])])
  }

  async function deleteField(fieldUID: string) {
    if (primaryField.value?.uid === fieldUID) {
      Message.error(t('base.primaryFieldUndeletable'))
      return
    }
    const actions: Action[] = [{ action: 'field.delete', fieldUID }]
    for (const v of views.value) {
      const config = cleanViewConfig(v.config, fieldUID, 'delete')
      if (config) actions.push({ action: 'view.set', viewUID: v.uid, view: { config: config as unknown as Record<string, unknown> } })
    }
    submit([op('DeleteField', actions)])
  }

  /** Adds the missing options to the select field, and returns the option UIDs keyed by name. */
  async function ensureOptions(fieldUID: string, names: string[]): Promise<Map<string, string>> {
    const field = fields.value.find((f) => f.uid === fieldUID)
    const map = new Map<string, string>()
    if (!field || (field.type !== 'single_select' && field.type !== 'multi_select')) return map
    const md = field.metadata as { options: SelectOption[]; default: unknown }
    const options = [...md.options]
    for (const name of names) {
      let opt = options.find((o) => o.name === name)
      if (!opt) {
        if ('optionsReference' in field.metadata && field.metadata.optionsReference) continue
        opt = { uid: newOptionUID(), name, color: options.length }
        options.push(opt)
      }
      map.set(name, opt.uid)
    }
    if (options.length !== md.options.length) {
      submit([op('AddOptions', [{ action: 'field.set', fieldUID, field: { metadata: { ...md, options } } }])])
    }
    return map
  }

  // ---- Field shortcuts ----

  async function loadShortcutCatalog() {
    if (!project.value) return
    try {
      shortcutCatalog.value = await shortcutsApi.list(pid())
    } catch (e) {
      toastError(e)
    }
  }

  function shortcutManifest(id: string | undefined) {
    return id ? shortcutCatalog.value.find((m) => m.id === id) : undefined
  }

  async function loadShortcutJobs() {
    const tableUID = activeTableUID.value
    if (!project.value || !tableUID) return
    const projectUID = pid()
    const version = ++shortcutJobsVersion
    try {
      const jobs = await shortcutsApi.jobs(projectUID, tableUID)
      if (version !== shortcutJobsVersion || project.value?.uid !== projectUID || tableUID !== activeTableUID.value) return
      shortcutJobs.value = new Map(jobs.map((j) => [`${j.recordUID}:${j.fieldUID}`, j]))
    } catch {
      // The statuses are refreshed by the next message or reconnection.
    }
  }

  function onShortcutJobs(data: ShortcutJobsMessage) {
    if (data.tableUID !== activeTableUID.value) return
    if (data.reload) {
      void loadShortcutJobs()
      return
    }

    // A snapshot requested before this push must not overwrite its newer statuses.
    shortcutJobsVersion++
    const next = new Map(shortcutJobs.value)
    for (const job of data.jobs) {
      const key = `${job.recordUID}:${job.fieldUID}`
      if (job.status === 'done') next.delete(key)
      else next.set(key, job)
    }
    shortcutJobs.value = next
  }

  function shortcutJob(recordUID: string, fieldUID: string) {
    return shortcutJobs.value.get(`${recordUID}:${fieldUID}`)
  }

  /** Queues the cells of the shortcut field to generate on the server. */
  async function runShortcut(fieldUID: string, scope: ShortcutRunScope, recordUIDs?: string[]) {
    if (!ensureEditable()) return
    try {
      const n = await shortcutsApi.run(pid(), activeTableUID.value, fieldUID, scope, recordUIDs)
      Message.info(n ? t('shortcut.queued', { n }, n) : t('shortcut.nothingToGenerate'))
    } catch (e) {
      toastError(e)
    }
  }

  // ---- Records ----

  function defaultsOf(list: SLField[]): RecordData {
    const defaults = list.map((f) => [f.uid, defaultValueOf(f)] as const)
    return Object.fromEntries(defaults.filter(([, v]) => !isEmptyValue(v)))
  }

  /** The values of a new record. The read-only fields are dropped as the server rejects them, and the locked ones only take their defaults. */
  function newRecordData(data: RecordData, withDefaults: boolean): RecordData {
    const locked = fields.value.filter(isLockedField)
    const fixed = new Set([...fields.value.filter(isReadOnlyField), ...locked].map((f) => f.uid))
    const given = Object.entries(withDefaults ? { ...defaultsOf(fields.value), ...data } : data).filter(([uid]) => !fixed.has(uid))
    return cleanData({ ...Object.fromEntries(given), ...defaultsOf(locked) })
  }

  function pushHistory(entry: HistoryEntry) {
    undoStack.value = [...undoStack.value.slice(-49), entry]
    redoStack.value = []
  }

  const addRecordActions = (list: { uid: string; data: RecordData }[]): Action[] =>
    list.map((r) => ({ action: 'record.add', recordUID: r.uid, values: r.data }))

  async function createRecords(dataList: RecordData[], opts: { history?: boolean; withDefaults?: boolean } = {}) {
    if (!ensureEditable()) return []
    const list = dataList.map((d) => ({ uid: newRecordUID(), data: newRecordData(d, opts.withDefaults !== false) }))
    if (!list.length) return []
    const redo = [op('AddRecords', addRecordActions(list))]
    submit(redo)
    if (opts.history !== false) {
      pushHistory({ label: t('base.historyAddRecords'), undo: [op('DeleteRecords', [{ action: 'record.delete', recordUIDs: list.map((r) => r.uid) }])], redo })
    }
    return list.map((r) => recordMap.value.get(r.uid)).filter(Boolean) as SLRecord[]
  }

  async function createRecord(data: RecordData = {}) {
    const [r] = await createRecords([data])
    return r ?? null
  }

  /** Updates some fields of the records in batch, only the changed cells are submitted, and it can be undone. */
  async function updateRecords(patches: { uid: string; data: RecordData }[], label = t('base.historyEditRecords')) {
    if (!ensureEditable()) return
    const before: Action[] = []
    const after: Action[] = []
    let locked: SLField | undefined
    for (const p of patches) {
      const r = recordMap.value.get(p.uid)
      if (!r) continue
      const next = cleanData({ ...r.data, ...p.data })
      const prevValues: Record<string, CellValue> = {}
      const nextValues: Record<string, CellValue> = {}
      for (const uid of Object.keys(p.data)) {
        const field = fields.value.find((f) => f.uid === uid)
        if (field && isReadOnlyField(field)) continue
        if (JSON.stringify(r.data[uid] ?? null) === JSON.stringify(next[uid] ?? null)) continue
        if (field && isLockedField(field)) {
          locked = field
          continue
        }
        prevValues[uid] = r.data[uid] ?? null
        nextValues[uid] = next[uid] ?? null
      }
      if (!Object.keys(nextValues).length) continue
      before.push({ action: 'record.set', recordUID: r.uid, values: prevValues })
      after.push({ action: 'record.set', recordUID: r.uid, values: nextValues })
    }
    if (locked) tellLocked(locked)
    if (!after.length) return
    const redo = [op('SetRecord', after)]
    submit(redo)
    pushHistory({ label, undo: [op('SetRecord', before)], redo })
  }

  function updateCell(recordUID: string, fieldUID: string, value: CellValue) {
    return updateRecords([{ uid: recordUID, data: { [fieldUID]: value } }])
  }

  async function deleteRecords(uids: string[]) {
    const recordUIDs = uids.filter((uid) => recordMap.value.has(uid))
    if (!recordUIDs.length || !ensureEditable()) return
    const sync = activeSync.value
    const tableUID = activeTableUID.value
    Modal.warning({
      title: t('base.deleteRecordsTitle', { n: recordUIDs.length }, recordUIDs.length),
      content: t('base.deleteRecordsContent'),
      hideCancel: false,
      okText: t('common.delete'),
      cancelText: t('common.cancel'),
      okButtonProps: { status: 'danger' },
      onOk: () => {
        if (activeSync.value !== sync || activeTableUID.value !== tableUID) return
        const removed = recordUIDs.map((uid) => recordMap.value.get(uid)).filter(Boolean) as SLRecord[]
        if (!removed.length) return
        const redo = [op('DeleteRecords', [{ action: 'record.delete', recordUIDs: removed.map((r) => r.uid) }])]
        submit(redo)
        selectedRecords.value = selectedRecords.value.filter((u) => !recordUIDs.includes(u))
        if (expandedRecord.value && recordUIDs.includes(expandedRecord.value.uid)) expandedRecord.value = null
        // Undo recreates the records with the original UIDs, so the references of the other collaborators stay valid.
        pushHistory({ label: t('base.historyDeleteRecords'), undo: [op('AddRecords', addRecordActions(removed))], redo })
        Message.success(t('base.recordsDeleted', { n: removed.length }, removed.length))
      },
    })
  }

  /** Fields of a table, read from its sync if loaded. */
  async function tableFields(tableUID: string): Promise<SLField[]> {
    const sync = syncs.get(tableUID)
    if (sync && !sync.loading.value) return sync.fields.value
    return syncApi.fields(pid(), tableUID)
  }

  /** Polls the import started on the server until it finishes, the table list is refreshed before reporting the success. */
  async function trackImport(state: ImportState, tableName: string, watched = true) {
    const projectUID = pid()
    imports.value = {
      ...imports.value,
      [state.uid]: {
        state,
        tableName,
        watched,
      },
    }
    const update = (next: ImportState) => {
      const item = imports.value[state.uid]
      if (!item) return
      imports.value = {
        ...imports.value,
        [state.uid]: {
          ...item,
          state: next,
        },
      }
    }

    let current = state
    while (current.status === 'pending' || current.status === 'running') {
      await new Promise((resolve) => setTimeout(resolve, IMPORT_POLL_INTERVAL))
      if (project.value?.uid !== projectUID) return
      try {
        current = await importsApi.get(projectUID, state.uid)
      } catch {
        // Polled again after a network failure.
        continue
      }
      if (current.status === 'succeeded') await refreshTables()
      update(current)
    }

    const item = imports.value[state.uid]
    if (!item || item.watched) return
    if (current.status === 'succeeded') {
      Message.success(t('import.doneToast', { n: current.done.toLocaleString(), name: item.tableName }, current.done))
    } else {
      Message.error(t('import.failedToast', { name: item.tableName, msg: current.error ?? '' }))
    }
  }

  /** Marks whether the dialog shows the import, the result of an unwatched import is notified by a message. */
  function setImportWatched(uid: string, watched: boolean) {
    const item = imports.value[uid]
    if (!item) return
    imports.value = {
      ...imports.value,
      [uid]: {
        ...item,
        watched,
      },
    }
  }

  async function duplicateRecord(uid: string) {
    const r = recordMap.value.get(uid)
    if (!r) return null
    const [created] = await createRecords([{ ...r.data }], { withDefaults: false })
    return created ?? null
  }

  async function undo() {
    const entry = undoStack.value[undoStack.value.length - 1]
    if (!entry) return
    undoStack.value = undoStack.value.slice(0, -1)
    submit(entry.undo)
    redoStack.value = [...redoStack.value, entry]
    Message.info({ content: t('base.undone', { label: entry.label }), duration: 1200 })
  }

  async function redo() {
    const entry = redoStack.value[redoStack.value.length - 1]
    if (!entry) return
    redoStack.value = redoStack.value.slice(0, -1)
    submit(entry.redo)
    undoStack.value = [...undoStack.value, entry]
    Message.info({ content: t('base.redone', { label: entry.label }), duration: 1200 })
  }

  // ---- Views ----

  function updateViewConfig(patch: Partial<ViewConfig>, viewUID = activeViewUID.value) {
    const view = views.value.find((v) => v.uid === viewUID)
    if (!view) return
    const config = { ...view.config, ...patch }
    if (!canEdit.value) {
      localViewConfigs.value = { ...localViewConfigs.value, [viewUID]: config }
      if (!localConfigTipShown) {
        localConfigTipShown = true
        Message.info({ content: t('base.viewOnlyConfig'), duration: 3000 })
      }
      return
    }
    submit([op('SetViewConfig', [{ action: 'view.set', viewUID, view: { config: config as unknown as Record<string, unknown> } }])])
  }

  async function createView(type: ViewType, name?: string, config?: Partial<ViewConfig>) {
    if (!ensureEditable()) return null
    const info = viewTypeInfo(type)
    const base = name ?? info.defaultName
    let n = base
    for (let i = 2; views.value.some((v) => v.name === n); i++) n = `${base} ${i}`
    const extra: Partial<ViewConfig> = { ...config }
    if (type === 'kanban' && !extra.kanbanFieldUID) {
      extra.kanbanFieldUID = fields.value.find(isKanbanGroupField)?.uid
    }
    const action = addViewAction(n, type, defaultViewConfig(extra))
    submit([op('AddView', [action])])
    activeViewUID.value = action.viewUID!
    return views.value.find((v) => v.uid === action.viewUID) ?? null
  }

  async function renameView(viewUID: string, name: string) {
    const n = name.trim()
    if (!n) return
    submit([op('SetViewName', [{ action: 'view.set', viewUID, view: { name: n } }])])
  }

  async function duplicateView(viewUID: string) {
    const v = views.value.find((x) => x.uid === viewUID)
    if (!v) return
    return createView(v.type, t('base.copyName', { name: v.name }), JSON.parse(JSON.stringify(v.config)))
  }

  async function deleteView(viewUID: string) {
    if (!ensureEditable()) return
    if (views.value.length <= 1) {
      Message.error(t('base.keepOneView'))
      return
    }
    submit([op('DeleteView', [{ action: 'view.delete', viewUID }])])
    if (activeViewUID.value === viewUID) activeViewUID.value = views.value[0]?.uid ?? ''
  }

  async function moveView(viewUID: string, toIndex: number) {
    submit([op('MoveView', [{ action: 'view.move', viewUID, index: toIndex }])])
  }

  // Switch to the first view when the current one is deleted by another collaborator.
  watch(views, (list) => {
    if (activeViewUID.value && list.length && !list.some((v) => v.uid === activeViewUID.value)) {
      activeViewUID.value = list[0]!.uid
    }
  })

  function expandRecord(uid: string, list: string[] = [], comments = false) {
    expandedRecord.value = { uid, list, comments }
  }

  // Whoever has the record open sees what is new there.
  watch(
    () => expandedRecord.value?.uid,
    (recordUID) => {
      inbox.viewing = recordUID && !isPublic.value ? { tableUID: activeTableUID.value, recordUID } : null
    },
  )

  function openFieldEditor(state: FieldEditorState) {
    if (!ensureEditable()) return
    fieldEditor.value = state
  }

  return {
    identity,
    project,
    isPublic,
    sharedRootTableUID,
    sharedAccessError,
    sharedAccessChanged,
    accessDenied,
    role,
    canEdit,
    canManage,
    ensureEditable,
    tellLocked,
    tables: tableList,
    activeTableUID,
    fields,
    records,
    views,
    activeViewUID,
    loadingProject,
    loadingTable,
    undoStack,
    redoStack,
    expandedRecord,
    recordRequest,
    openRecord,
    requestRecord,
    onCommentChange,
    commentsVersion,
    resolveWriters,
    fieldEditor,
    selectedRecords,
    search,
    toolbarRequest,
    activeTable,
    activeView,
    ctx,
    hasTasks,
    taskProblems,
    focusedProblem,
    focusProblem,
    primaryField,
    recordMap,
    connection,
    pendingCount,
    refreshing,
    myClientId,
    members,
    loadMembers,
    onlineMembers,
    peerCells,
    setCellPresence,
    openProject,
    refreshNavigation,
    openSharedProject,
    closeProject,
    renameProject,
    setProjectAppearance,
    openTable,
    createTable,
    tableSaved,
    renameTable,
    deleteTable,
    duplicateTable,
    createField,
    updateField,
    moveField,
    deleteField,
    ensureOptions,
    createRecord,
    createRecords,
    updateRecords,
    updateCell,
    deleteRecords,
    duplicateRecord,
    tableFields,
    imports,
    trackImport,
    setImportWatched,
    undo,
    redo,
    updateViewConfig,
    createView,
    renameView,
    duplicateView,
    deleteView,
    moveView,
    expandRecord,
    openFieldEditor,
    shortcutCatalog,
    shortcutJobs,
    loadShortcutCatalog,
    shortcutManifest,
    shortcutJob,
    runShortcut,
  }
})
