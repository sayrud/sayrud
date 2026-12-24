// Table data structures aligned with the backend management API.

/** Permission on a project: owner, can manage, can edit or can view. */
export type ProjectRole = 'owner' | 'manager' | 'editor' | 'viewer'
/** Roles that can be granted to a collaborator. */
export type MemberRole = Exclude<ProjectRole, 'owner'>

export interface UserBrief {
  id: number
  email: string
  emailMd5: string
  userName: string
  avatarUrl?: string
  color: string
  /** The user is a bot calling the API with access tokens. */
  isBot?: boolean
  /** Owner of the personal bot, 0 for the humans and the system bots. */
  ownerId?: number
  /** Name of the owner of the personal bot, only filled in the member lists. */
  ownerName?: string
}

export interface Project {
  uid: string
  name: string
  icon?: string
  color?: string
  createdAt: string
  updatedAt: string
  role: ProjectRole
  owner: UserBrief | null
  /** The role is raised by the system admin, it is only returned when getting a single project. */
  adminAccess?: boolean
}

export interface ProjectMember {
  user: UserBrief
  role: ProjectRole
}

export interface SLTable {
  uid: string
  projectUID: string
  name: string
  position: number
  createdAt: string
  updatedAt: string
}

export type FieldType =
  | 'text'
  | 'long_text'
  | 'single_select'
  | 'multi_select'
  | 'datetime'
  | 'number'
  | 'checkbox'
  | 'member'
  | 'url'
  | 'relation'
  | 'attachment'
  | 'formula'
  | 'created_by'
  | 'created_at'
  | 'updated_by'
  | 'updated_at'

/** Fields whose values are read from the record itself, they are read-only. */
export type SystemFieldType = 'created_by' | 'created_at' | 'updated_by' | 'updated_at'

export interface SelectOption {
  uid: string
  name: string
  /** Index of the palette, see utils/colors.ts. */
  color: number
  /** Stable identity in the referenced source field. */
  sourceUID?: string
}

export interface OptionReference {
  tableUID: string
  fieldUID: string
  match?: 'all' | 'any'
  conditions: (QueryFilter & { valueFieldUID?: string })[]
}

export interface TextMetadata {
  default: string
}

export interface SingleSelectMetadata {
  options: SelectOption[]
  optionsReference?: OptionReference
  /** UID of the default option, empty means no default value. */
  default: string
  /** Buttons of the records by which the people ask the writer of the field for something. */
  actions?: FieldAction[]
}

/** A button asking the writer of a field for something, e.g. to stop a task, the same as db.FieldAction of the backend. */
export interface FieldAction {
  uid: string
  name: string
  /** A key of ACTION_ICONS. */
  icon?: string
  /** The question asked before. */
  confirm?: string
  /** UIDs of the options with which a record offers the action, empty for all of them. */
  options?: string[]
}

export interface MultiSelectMetadata {
  options: SelectOption[]
  optionsReference?: OptionReference
  default: string[]
}

export interface DateTimeMetadata {
  format: string
  with_time: boolean
  /** Empty means no default value, "now" means the creation time of the record. */
  default: string
}

export interface NumberMetadata {
  format: string
  default: number | null
}

export type CheckboxMetadata = Record<string, never>

export type AttachmentMetadata = Record<string, never>

export type Attachment = import('@/api/api').Attachment

export type URLMetadata = Record<string, never>

/** Value of a url field: a web address and its optional title. */
export interface LinkValue {
  url: string
  title?: string
}

export interface RelationMetadata {
  /** Table of the linked records, which may be the table of the field itself. */
  tableUID: string
  /** Allows more than one record in a cell. */
  multiple: boolean
  /** Maintains a field of the linked table which links back. */
  twoWay?: boolean
  /** The field linking back, set by the server. */
  peerFieldUID?: string
}

export interface FormulaMetadata {
  /** The expression references the fields by {fldXXXXXXX}. */
  exp: string
}

export interface MemberMetadata {
  /** Allows more than one member in a cell. */
  multiple: boolean
  /** Only the bots can be chosen. */
  botsOnly?: boolean
  /** The members of the new records, "@me" stands for the user creating the record. */
  default?: (number | '@me')[]
}

export interface SystemTimeMetadata {
  format: string
  with_time: boolean
}

export type WriterMetadata = Record<string, never>

/** The user or the workflow writing a record, both are absent if unknown. */
export type RecordWriter = import('@/api/api').RecordWriter

/** The pending question of a record, asked in the comment to some members or anyone. */
export type RecordAttention = import('@/api/api').RecordAttention

/** What has been asked of the writer of a field for a record: an action, or another value. */
export type RecordRequest = import('@/api/api').RecordRequest

export interface FieldMetadataMap {
  text: TextMetadata
  /** The values are Markdown texts. */
  long_text: TextMetadata
  single_select: SingleSelectMetadata
  multi_select: MultiSelectMetadata
  datetime: DateTimeMetadata
  number: NumberMetadata
  checkbox: CheckboxMetadata
  member: MemberMetadata
  url: URLMetadata
  relation: RelationMetadata
  attachment: AttachmentMetadata
  formula: FormulaMetadata
  created_by: WriterMetadata
  created_at: SystemTimeMetadata
  updated_by: WriterMetadata
  updated_at: SystemTimeMetadata
}

export type FieldMetadata = FieldMetadataMap[FieldType]

/** Shortcut attached to a field, which generates the cell values from the other fields on the server. */
export interface FieldShortcut {
  /** UID of a custom shortcut. */
  id: string
  /** Configured values keyed by form item key, field_select stores the field UID and prompt references the fields by {fldXXXXXXX}. */
  inputs: Record<string, string>
  /** Regenerates the cell when any referenced field of the record changes. */
  autoUpdate: boolean
}

/** A kind of writers which the values of a field can be restricted to. The people using the app are always human. */
export type WriterKind = 'human' | 'bot' | 'workflow'

/** The part a field plays in the agent tasks of its table, by which the reports of the agents find the fields to write. */
export type FieldRole = 'stage' | 'outcome' | 'report' | 'ended_at' | 'progress_at' | 'stalled' | 'agent' | 'requester' | 'watchers' | 'mandate'

export interface SLField<T extends FieldType = FieldType> {
  /** Identifier of the field, which is also the key of its values in the record data. */
  uid: string
  /** Table of the field. */
  tableUID: string
  /** Title of the field. */
  label: string
  /** Type of the field. */
  type: T
  /** Type-specific configuration, e.g. select options or the formula expression. */
  metadata: FieldMetadataMap[T]
  /** Order of the field in the table, starting from 0. The first field is the primary field. */
  position: number
  /** Absent if the values are edited by the users. */
  shortcut?: FieldShortcut
  /** Kinds of the writers who can change the values, absent for everyone who can edit the records. */
  writers?: WriterKind[]
  /** The part the field plays in the agent tasks of the table, absent for the ordinary fields. */
  role?: FieldRole
  /** Time the field was created, in ISO 8601. */
  createdAt: string
  /** Time the field was last updated, in ISO 8601. */
  updatedAt: string
}

/** Cell value: string for text and long text, option UID for single select, option UID[] for multiple select, attachment files, RFC 3339 string for date, number and boolean for checkbox,
 * user ID[] for member, a link for url, record UID[] for relation, and the writer for created_by / updated_by. */
export type CellValue = string | number | boolean | string[] | number[] | Attachment[] | LinkValue | RecordWriter | null | undefined

export type RecordData = Record<string, CellValue>

export interface SLRecord {
  uid: string
  tableUID: string
  data: RecordData
  createdAt: string
  updatedAt: string
  createdBy?: RecordWriter
  updatedBy?: RecordWriter
  /** Number of the comments, absent if none and for the public shares. */
  commentCount?: number
  /** The pending question of a bot on the record, absent if none and in the public shares. */
  attention?: RecordAttention
  /** What has been asked for and not been answered yet, absent if none and in the public shares. */
  request?: RecordRequest
}

// ---- Query ----

/** eq ~ like are the same as the backend FilterOperation, empty / not_empty are only supported by the frontend. */
export type FilterOperation =
  | 'eq'
  | 'neq'
  | 'gt'
  | 'lt'
  | 'gte'
  | 'lte'
  | 'in'
  | 'nin'
  | 'like'
  | 'empty'
  | 'not_empty'

export interface QueryFilter {
  fieldUID: string
  operation: FilterOperation
  /** A string as the backend, a JSON array string for in / nin. */
  value: string
  /** The alternatives, the condition is met if it or any of them is. */
  or?: QueryFilter[]
}

export type SortOrder = 'asc' | 'desc'

export interface QuerySort {
  fieldUID: string
  order: SortOrder
}

export interface QueryGroup {
  fieldUID: string
  order?: SortOrder
}

export type FilterConjunction = 'and' | 'or'

export interface QueryRecordsOptions {
  filter?: QueryFilter[]
  /** The backend only supports and for now. */
  conjunction?: FilterConjunction
  order?: QuerySort[]
  group?: QueryGroup[]
  limit?: number
  offset?: number
}

// ---- View ----

export type ViewType = 'grid' | 'kanban' | 'gallery' | 'form'

export type RowHeight = 'short' | 'medium' | 'tall' | 'extra'

export type SummaryType =
  | 'none'
  | 'count_all'
  | 'count_filled'
  | 'count_empty'
  | 'count_unique'
  | 'percent_filled'
  | 'percent_empty'
  | 'sum'
  | 'average'
  | 'max'
  | 'min'
  | 'checked'
  | 'unchecked'
  | 'percent_checked'
  | 'earliest'
  | 'latest'

export interface FormFieldConfig {
  fieldUID: string
  required: boolean
  hidden: boolean
}

export interface ViewConfig {
  filter: QueryFilter[]
  conjunction: FilterConjunction
  sort: QuerySort[]
  group: QueryGroup[]
  hiddenFields: string[]
  fieldWidths: Record<string, number>
  rowHeight: RowHeight
  /** Number of frozen field columns, excluding the row number column. */
  frozenCount: number
  summary: Record<string, SummaryType>
  kanbanFieldUID?: string
  form?: {
    title: string
    description: string
    fields: FormFieldConfig[]
  }
}

export interface SLView {
  uid: string
  tableUID: string
  name: string
  type: ViewType
  config: ViewConfig
  position: number
}
