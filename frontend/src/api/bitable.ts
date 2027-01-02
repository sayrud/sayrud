import type { Attachment, FieldType, MemberRole, Project, ProjectMember, RecordData, SelectOption, SLField, SLRecord, SLTable, SLView, UserBrief } from '@/types/bitable'
import type { Changeset } from '@/collab/types'
import type {
  Import,
  ImportUpload,
  RequestParams,
  RequestRecord,
  SLField as ApiField,
  SLRecord as ApiRecord,
  SLView as ApiView,
  ResolvedMembers,
  StartImport,
} from './api'
import { client } from './client'

export interface ProjectListItem extends Project {
  tableCount: number
}

export interface TableSnapshot {
  rev: number
  fields: SLField[]
  views: SLView[]
  records: SLRecord[]
}

// The generated types describe metadata / config / data as loose records, narrow them to the precise frontend types.
const asFields = (list: ApiField[]) => list as unknown as SLField[]
const asRecords = (list: ApiRecord[]) => list as unknown as SLRecord[]
const asViews = (list: ApiView[]) => list as unknown as SLView[]

export const attachmentsApi = {
  upload: async (projectUID: string, field: SLField, file: File, params: RequestParams = {}): Promise<Attachment> =>
    (await client.projects.uploadAttachment(projectUID, field.tableUID, field.uid, { file }, params)).data,
}

export type ImportState = Import
export type { ImportUpload, StartImport }
export type { ImportSheet } from './api'

export const importsApi = {
  /** Uploads the file and returns the preview of its sheets, onProgress receives the uploaded ratio. */
  upload: async (projectUID: string, file: File, onProgress?: (ratio: number) => void): Promise<ImportUpload> =>
    (await client.projects.uploadImport(projectUID, { file }, {
      onUploadProgress: (e) => onProgress?.(e.total ? e.loaded / e.total : 0),
    })).data,
  /** Starts writing the mapped columns in the background, the import is polled by get. */
  start: async (projectUID: string, importUID: string, data: StartImport): Promise<ImportState> =>
    (await client.projects.startImport(projectUID, importUID, data)).data,
  /** Returns the progress of the import, a failed import has written nothing. */
  get: async (projectUID: string, importUID: string): Promise<ImportState> =>
    (await client.projects.getImport(projectUID, importUID)).data,
}

export const projectsApi = {
  list: async () => (await client.projects.listProjects({ pageSize: 1000 })).data as { projects: ProjectListItem[]; total: number },
  get: async (projectUID: string) => (await client.projects.getProject(projectUID)).data as Project,
  create: async (name: string) => (await client.projects.createProject({ name })).data as Project,
  update: async (projectUID: string, patch: string | Partial<Pick<Project, 'name' | 'icon' | 'color'>>) => {
    await client.projects.updateProject(projectUID, typeof patch === 'string' ? { name: patch } : patch)
  },
  moveNavigation: async (projectUID: string, uid: string, targetUID: string, after: boolean) =>
    (await client.projects.moveProjectNavigation(projectUID, { uid, targetUID, after })).data,
  delete: async (projectUID: string) => {
    await client.projects.deleteProject(projectUID)
  },
  transferOwner: async (projectUID: string, userID: number) => {
    await client.projects.transferProjectOwner(projectUID, { userID })
  },
}

export const membersApi = {
  list: async (projectUID: string) => (await client.projects.listProjectMembers(projectUID)).data as ProjectMember[],
  lookup: async (projectUID: string, email: string) =>
    (await client.projects.lookupProjectMemberCandidate(projectUID, { email })).data as UserBrief,
  /** Finds the enabled bots by name or email, they are added by email like the other users. */
  searchBots: async (projectUID: string, keyword: string) =>
    (await client.projects.searchProjectMemberBots(projectUID, { keyword })).data as UserBrief[],
  add: async (projectUID: string, email: string, role: MemberRole) =>
    (await client.projects.addProjectMember(projectUID, { email, role })).data as ProjectMember,
  update: async (projectUID: string, userID: number, role: MemberRole) => {
    await client.projects.updateProjectMember(projectUID, userID, { role })
  },
  remove: async (projectUID: string, userID: number) => {
    await client.projects.removeProjectMember(projectUID, userID)
  },
}

export type { ResolvedMembers }

export const tablesApi = {
  list: async (projectUID: string) => (await client.projects.listTables(projectUID, { pageSize: 1000 })).data,
  create: async (projectUID: string, name: string) => (await client.projects.createTable(projectUID, { name })).data as SLTable,
  update: async (projectUID: string, tableUID: string, name: string) => {
    await client.projects.updateTable(projectUID, tableUID, { name })
  },
  delete: async (projectUID: string, tableUID: string) => {
    await client.projects.deleteTable(projectUID, tableUID)
  },
  fieldTypes: async (projectUID: string) => (await client.projects.listFieldTypes(projectUID)).data as Record<FieldType, string>,
}

export const recordsApi = {
  /** Asks the writer of the field for an action or another value, a retry with the same idempotencyKey asks only once. */
  request: async (projectUID: string, tableUID: string, recordUID: string, request: RequestRecord, idempotencyKey: string) => {
    await client.projects.requestRecord(projectUID, tableUID, recordUID, request, { headers: { 'Idempotency-Key': idempotencyKey } })
  },
  /** The address referring to the record, by which people without access to it can look up its title and stage. */
  reference: async (projectUID: string, tableUID: string, recordUID: string) =>
    window.location.origin + (await client.projects.getRecordReference(projectUID, tableUID, recordUID)).data.path,
}

export const syncApi = {
  options: async (projectUID: string, field: SLField, data: RecordData) =>
    (await client.projects.resolveFieldOptions(projectUID, field.tableUID, { fieldUID: field.uid, type: field.type, metadata: field.metadata, data })).data as unknown as SelectOption[],
  ...createSyncApi(),
}

/** Selects the authorized read endpoints; revision paging and response conversion are shared. */
export function createSyncApi(shareToken?: string) {
  return {
    snapshot: async (projectUID: string, tableUID: string): Promise<TableSnapshot> => {
      const s = (await (shareToken
        ? client.shares.getSharedSnapshot(shareToken, tableUID)
        : client.projects.getTableSnapshot(projectUID, tableUID))).data
      return { rev: s.rev, fields: asFields(s.fields), views: asViews(s.views), records: asRecords(s.records) }
    },
    /** Fetches all the changesets after since, following the pages automatically. */
    changesets: async (projectUID: string, tableUID: string, since: number): Promise<Changeset[]> => {
      const all: Changeset[] = []
      for (;;) {
        const resp = (await (shareToken
          ? client.shares.listSharedChangesets(shareToken, tableUID, { since })
          : client.projects.listChangesets(projectUID, tableUID, { since }))).data
        all.push(...(resp.changesets as Changeset[]))
        if (!resp.hasMore || !resp.changesets.length) return all
        since = resp.changesets[resp.changesets.length - 1]!.rev
      }
    },
    fields: async (projectUID: string, tableUID: string) => asFields((await (shareToken
      ? client.shares.listSharedFields(shareToken, tableUID)
      : client.projects.listFields(projectUID, tableUID))).data),
    views: async (projectUID: string, tableUID: string) => asViews((await (shareToken
      ? client.shares.listSharedViews(shareToken, tableUID)
      : client.projects.listViews(projectUID, tableUID))).data),
    /** Resolves the users who are or were members and the workflows referenced by the member and system fields, at most 1000 of each. */
    resolveMembers: async (projectUID: string, tableUID: string, userIDs: number[], workflowIDs: number[]): Promise<ResolvedMembers> => {
      const data = { userIDs, workflowIDs }
      return (await (shareToken
        ? client.shares.resolveSharedMembers(shareToken, tableUID, data)
        : client.projects.resolveProjectMembers(projectUID, data))).data
    },
    fetchRecords: async (projectUID: string, tableUID: string, uids: string[]) => {
      const out: SLRecord[] = []
      for (let i = 0; i < uids.length; i += 1000) {
        const data = { uids: uids.slice(i, i + 1000) }
        out.push(...asRecords((await (shareToken
          ? client.shares.fetchSharedRecords(shareToken, tableUID, data)
          : client.projects.fetchRecords(projectUID, tableUID, data))).data))
      }
      return out
    },
  }
}

export type SyncReadApi = ReturnType<typeof createSyncApi>
