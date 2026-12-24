<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { Bot } from '@lucide/vue'
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { workflowsApi } from '@/api/workflow'
import UserAvatar from '@/components/common/UserAvatar.vue'
import { useBaseStore } from '@/stores/base'
import { useProjectWorkflowsStore } from '@/stores/projectWorkflows'
import { browserTimezone } from '@/stores/workflowEditor'
import { memberChoices } from '@/utils/directory'
import { TABLE_TEMPLATES } from '@/utils/tableTemplates'

const visible = defineModel<boolean>('visible', { default: false })
const emit = defineEmits<{ created: [tableUID: string] }>()
const { t } = useI18n()
const store = useBaseStore()
const workflows = useProjectWorkflowsStore()

const template = shallowRef(TABLE_TEMPLATES[0]!)
const name = ref('')
const botId = ref<number>()
const withReminders = ref(true)
const saving = ref(false)
const bots = computed(() => memberChoices({ botsOnly: true }))
/** The bots who can only view, they need to edit the records to write their reports. */
const viewers = ref(new Set<number>())

function choose(item: typeof template.value) {
  template.value = item
  name.value = item.name
  for (let i = 1; store.tables.some((table) => table.name === name.value); i++) name.value = `${item.name} ${i}`
}

watch(
  visible,
  async (v) => {
    if (!v) return
    choose(TABLE_TEMPLATES[0]!)
    botId.value = undefined
    withReminders.value = true
    const members = await store.loadMembers()
    viewers.value = new Set(members.filter((m) => m.role === 'viewer').map((m) => m.user.id))
    if (bots.value.length === 1) botId.value = bots.value[0]!.id
  },
  { immediate: true },
)

/** Creates and publishes the workflows reminding of the tasks of the table. */
async function createReminders(tableUID: string, tableName: string) {
  const projectUID = store.project!.uid
  await store.tableSaved(tableUID)
  for (const { template: kind, name: nameOf } of template.value.reminders) {
    const draft = await workflowsApi.create(projectUID, { name: nameOf(tableName).slice(0, 64), triggerType: 'date_reached', template: kind, tableUID, timezone: browserTimezone() })
    workflows.upsert(draft)
    const { workflow } = await workflowsApi.publish(projectUID, draft.uid, draft.draftVersion)
    if (workflow) workflows.upsert(workflow)
  }
}

async function create() {
  if (!name.value.trim() || saving.value) return
  saving.value = true
  try {
    const table = await store.createTable(name.value.trim(), template.value.create(botId.value))
    if (withReminders.value && store.canManage) {
      // The table is there without them, and they can still be built by hand.
      await createReminders(table.uid, table.name).catch((e) => Message.warning(t('tableTemplate.remindersFailed', { reason: e instanceof Error ? e.message : String(e) })))
    }
    visible.value = false
    emit('created', table.uid)
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <a-modal v-model:visible="visible" :title="t('tableTemplate.title')" width="min(520px, 100vw)" title-align="start" unmount-on-close>
    <div class="templates" role="radiogroup" :aria-label="t('tableTemplate.title')">
      <button
        v-for="item in TABLE_TEMPLATES"
        :key="item.id"
        type="button"
        role="radio"
        :aria-checked="item === template"
        class="template"
        :class="{ active: item === template }"
        @click="choose(item)"
      >
        <span class="template-icon"><Bot :size="20" /></span>
        <span class="template-text">
          <span class="template-name">{{ item.name }}</span>
          <span class="text-desc">{{ item.description }}</span>
        </span>
      </button>
    </div>
    <a-form :model="{ name, botId, withReminders }" layout="vertical" @submit-success="create">
      <a-form-item field="name" :label="t('tableTemplate.name')" required>
        <a-input v-model="name" :max-length="100" />
      </a-form-item>
      <a-form-item v-if="template.withBot" field="botId" :label="t('agentTask.agent')" :help="bots.length ? t('tableTemplate.botHelp') : t('tableTemplate.noBots')">
        <a-select v-model="botId" :placeholder="t('tableTemplate.botPlaceholder')" :disabled="!bots.length" allow-clear>
          <a-option v-for="u in bots" :key="u.id" :value="u.id" :label="u.userName">
            <span class="bot-option">
              <UserAvatar :name="u.userName" :color="u.color" :avatar-url="u.avatarUrl" bot :size="18" />
              <span>{{ u.userName }}</span>
            </span>
          </a-option>
        </a-select>
        <template v-if="botId && viewers.has(botId)" #extra><span class="viewer">{{ t('tableTemplate.botIsViewer') }}</span></template>
      </a-form-item>
      <a-form-item v-if="template.reminders.length && store.canManage" field="withReminders" hide-label :help="t('tableTemplate.remindersHelp')">
        <a-checkbox v-model="withReminders">{{ t('tableTemplate.reminders') }}</a-checkbox>
      </a-form-item>
    </a-form>
    <template #footer>
      <a-button @click="visible = false">{{ t('common.cancel') }}</a-button>
      <a-button type="primary" :loading="saving" :disabled="!name.trim()" @click="create">{{ t('tableTemplate.create') }}</a-button>
    </template>
  </a-modal>
</template>

<style scoped>
.templates {
  display: grid;
  gap: 8px;
  margin-bottom: 20px;
}
.template {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--color-border-2);
  border-radius: 8px;
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.template.active {
  border-color: var(--color-primary);
  background: var(--color-primary-lighter);
}
.template-icon {
  display: inline-flex;
  color: var(--color-primary);
}
.template-text {
  display: grid;
  gap: 2px;
}
.template-name {
  font-weight: 600;
  color: var(--color-text-1);
}
.bot-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.viewer {
  color: rgb(var(--warning-6));
}
</style>
