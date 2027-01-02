import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import type { TestContext } from 'node:test'
import { createPinia } from 'pinia'
import ts from 'typescript'
import { ref, shallowRef } from 'vue'

import type { Operation } from '../src/collab/types.ts'
import type { useBaseStore } from '../src/stores/base.ts'
import type { SLField, SLRecord, SLView } from '../src/types/bitable.ts'
import * as directory from '../src/utils/directory.ts'
import * as engine from '../src/utils/engine.ts'
import * as fieldTypes from '../src/utils/fieldTypes.ts'
import * as format from '../src/utils/format.ts'
import * as formula from '../src/utils/formula.ts'
import * as id from '../src/utils/id.ts'
import * as linked from '../src/utils/linkedTables.ts'
import * as titles from '../src/utils/recordTitle.ts'
import * as templates from '../src/utils/tableTemplates.ts'
import * as taskHealth from '../src/utils/taskHealth.ts'
import * as view from '../src/utils/view.ts'
import * as writers from '../src/utils/writers.ts'

const require = createRequire(import.meta.url)

/** Evaluates the module of the app with the dependencies replaced. */
export function loadModule<T>(path: string, dependencies: Record<string, unknown>): T {
  const source = readFileSync(new URL(path, import.meta.url), 'utf8')
  const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const module = { exports: {} as T }
  new Function('require', 'module', 'exports', compiled)((name: string) => dependencies[name] ?? (name.startsWith('@/') ? {} : require(name)), module, module.exports)
  return module.exports
}

export const settle = () => new Promise((resolve) => setTimeout(resolve))

export const record = (uid: string, data: SLRecord['data'] = {}): SLRecord => ({ uid, tableUID: '', data, createdAt: '', updatedAt: '' })

/** Creates the store of a project whose tables are served from the data. */
export function newBaseStore(t: TestContext, data: Record<string, { fields: SLField[]; records: SLRecord[] }>) {
  const syncs: Sync[] = []
  const loads = new Map<string, Promise<void>>()
  const submitted: Operation[] = []
  const messages: string[] = []
  class Sync {
    loading = ref(true)
    pendingCount = ref(0)
    idle = true
    disposed = false
    views = ref<Partial<SLView>[]>([{ uid: 'view', config: undefined }])
    fields
    records
    private started?: Promise<void>
    constructor(_socket: unknown, _projectUID: string, readonly tableUID: string) {
      this.fields = shallowRef<SLField[]>([])
      this.records = shallowRef<SLRecord[]>([])
      syncs.push(this)
    }
    get data() { return { fields: this.fields.value, records: this.records.value, views: this.views.value } }
    start() { return (this.started ??= this.load()) }
    private async load() {
      await loads.get(this.tableUID)
      this.fields.value = data[this.tableUID]!.fields
      this.records.value = data[this.tableUID]!.records
      this.loading.value = false
    }
    submit(operations: Operation[]) { submitted.push(...operations) }
    saved: () => Promise<void> = async () => {}
    dispose() { this.disposed = true }
  }
  const { useBaseStore: use } = loadModule<{ useBaseStore: typeof useBaseStore }>('../src/stores/base.ts', {
    '@arco-design/web-vue': { Message: { error: assert.fail, info: (message: { content: string }) => messages.push(message.content) } },
    '@/api/bitable': {
      projectsApi: { get: async (uid: string) => ({ uid, role: 'editor' }) },
      tablesApi: {
        list: async () => ({ tables: Object.keys(data).map((uid) => ({ uid, name: uid })) }),
        create: async (_projectUID: string, name: string) => {
          data[name] = { fields: [], records: [] }
          return { uid: name, name }
        },
      },
      membersApi: { list: async () => [] },
      syncApi: { resolveMembers: async () => ({ users: [], workflows: [] }) },
    },
    '@/api/shortcut': { shortcutsApi: { list: async () => [], jobs: async () => [] } },
    '@/collab/socket': { ProjectSocket: class { on() { return () => {} } connect() {} close() {} send() {} } },
    '@/collab/tableSync': { TableSync: Sync },
    '@/stores/auth': { useAuthStore: () => ({}) },
    '@/stores/inbox': { useInboxStore: () => ({ viewing: null }) },
    '@/stores/projectWorkflows': { useProjectWorkflowsStore: () => ({ load: async () => {} }) },
    '@/i18n': { i18n: { global: { locale: ref('en') } }, t: (key: string) => key },
    '@/utils/role': { roleAtLeast: () => true },
    '@/utils/directory': directory,
    '@/utils/engine': engine,
    '@/utils/fieldTypes': fieldTypes,
    '@/utils/format': format,
    '@/utils/formula': formula,
    '@/utils/id': id,
    '@/utils/linkedTables': linked,
    '@/utils/recordTitle': titles,
    '@/utils/tableTemplates': templates,
    '@/utils/taskHealth': taskHealth,
    '@/utils/view': view,
    '@/utils/writers': writers,
  })
  const store = use(createPinia())
  t.after(() => { store.closeProject(); store.$dispose() })
  return { store, syncs, loads, submitted, messages }
}
