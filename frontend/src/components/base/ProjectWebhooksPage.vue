<script setup lang="ts">
import { Message, Modal, type TableColumnData } from '@arco-design/web-vue'
import { PanelLeftOpen, Plus } from '@lucide/vue'
import dayjs from 'dayjs'
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { webhooksApi, type Webhook } from '@/api/webhooks'
import StateIllustration from '@/components/common/StateIllustration.vue'
import PageHeader from '@/components/console/PageHeader.vue'
import SettingsSection from '@/components/console/SettingsSection.vue'
import TokenSecret from '@/components/tokens/TokenSecret.vue'
import { useSecretGuard } from '@/composables/useSecretGuard'
import { userName } from '@/utils/directory'
import { canResume, webhookHost, webhookStatusColor } from '@/utils/webhooks'

import WebhookDeliveriesDrawer from './WebhookDeliveriesDrawer.vue'
import WebhookFormModal from './WebhookFormModal.vue'
import { eventTypeLabel, statusLabel } from './webhookLabels'

/** The webhooks of the project, for the managers. */
const props = defineProps<{ projectUid: string; tables: { uid: string; name: string }[]; sidebarCollapsed?: boolean }>()
const emit = defineEmits<{ expandSidebar: [] }>()
const { t } = useI18n()

const webhooks = ref<Webhook[]>([])
const loading = ref(true)
const loadError = ref('')
const formVisible = ref(false)
const editing = ref<Webhook | null>(null)
const deliveriesVisible = ref(false)
const inspecting = ref<Webhook | null>(null)
const busy = ref('')
const resuming = ref<Webhook | null>(null)
const skipBacklog = ref(false)
const secret = ref('')
const secretVisible = ref(false)
const { copied, requestClose } = useSecretGuard(secret, () => (secretVisible.value = false))

const columns = computed<TableColumnData[]>(() => [
  { title: t('webhookPage.endpoint'), slotName: 'endpoint', width: 250 },
  { title: t('webhookPage.form.eventTypes'), slotName: 'events', width: 200 },
  { title: t('webhookPage.form.tables'), slotName: 'tables', width: 130 },
  { title: t('webhookPage.statusTitle'), slotName: 'status', width: 150 },
  { title: t('webhookPage.lastDelivery'), slotName: 'last', width: 140 },
  { title: t('common.actions'), slotName: 'actions', width: 180, fixed: 'right' },
])
const disabled = computed(() => webhooks.value.filter((w) => w.status === 'disabled'))
const tableName = (uid: string) => props.tables.find((table) => table.uid === uid)?.name ?? t('webhookPage.deletedTable')
const formatTime = (time?: string | null) => (time ? dayjs(time).format('YYYY-MM-DD HH:mm') : '—')

let request = 0
async function load() {
  const current = ++request
  loading.value = true
  loadError.value = ''
  try {
    const list = await webhooksApi.list(props.projectUid)
    if (current === request) webhooks.value = list
  } catch (e) {
    if (current === request) loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (current === request) loading.value = false
  }
}

function replace(webhook: Webhook) {
  const index = webhooks.value.findIndex((w) => w.uid === webhook.uid)
  if (index >= 0) webhooks.value.splice(index, 1, webhook)
  else webhooks.value.push(webhook)
}

function create() {
  editing.value = null
  formVisible.value = true
}

function edit(webhook: Webhook) {
  editing.value = webhook
  formVisible.value = true
}

function showDeliveries(webhook: Webhook) {
  inspecting.value = webhook
  deliveriesVisible.value = true
}

async function run(webhook: Webhook, action: () => Promise<void>) {
  if (busy.value) return
  busy.value = webhook.uid
  try {
    await action()
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    busy.value = ''
  }
}

function sendTest(webhook: Webhook) {
  run(webhook, async () => {
    const delivery = await webhooksApi.test(props.projectUid, webhook.uid)
    if (delivery.status === 'succeeded') Message.success(t('webhookPage.deliveries.testSucceeded'))
    else Message.warning(t('webhookPage.deliveries.testFailed', { error: delivery.error }))
  })
}

function pause(webhook: Webhook) {
  run(webhook, async () => {
    replace(await webhooksApi.update(props.projectUid, webhook.uid, {
      url: webhook.url,
      description: webhook.description,
      eventTypes: webhook.eventTypes,
      tableUIDs: webhook.tableUIDs,
      botId: webhook.botId,
      enabled: false,
    }))
    Message.success(t('webhookPage.paused'))
  })
}

function askResume(webhook: Webhook) {
  resuming.value = webhook
  skipBacklog.value = false
}

async function confirmResume() {
  const webhook = resuming.value
  if (!webhook) return
  await run(webhook, async () => {
    replace(await webhooksApi.resume(props.projectUid, webhook.uid, skipBacklog.value))
    resuming.value = null
    Message.success(t('webhookPage.resumed'))
  })
}

function regenerate(webhook: Webhook) {
  Modal.confirm({
    title: t('webhookPage.regenerateTitle'),
    content: t('webhookPage.regenerateContent'),
    okText: t('webhookPage.regenerate'),
    onBeforeOk: async () => {
      try {
        const result = await webhooksApi.regenerateSecret(props.projectUid, webhook.uid)
        replace(result.webhook)
        secret.value = result.secret
        copied.value = false
        secretVisible.value = true
        return true
      } catch (e) {
        Message.error(e instanceof Error ? e.message : String(e))
        return false
      }
    },
  })
}

function remove(webhook: Webhook) {
  Modal.confirm({
    title: t('webhookPage.deleteTitle'),
    content: () => h('span', t('webhookPage.deleteContent', { url: webhook.url })),
    okText: t('common.delete'),
    okButtonProps: { status: 'danger' },
    onBeforeOk: async () => {
      try {
        await webhooksApi.remove(props.projectUid, webhook.uid)
        webhooks.value = webhooks.value.filter((w) => w.uid !== webhook.uid)
        Message.success(t('common.deleted'))
        return true
      } catch (e) {
        Message.error(e instanceof Error ? e.message : String(e))
        return false
      }
    },
  })
}

onMounted(load)
onBeforeUnmount(() => { request++ })
</script>

<template>
  <section class="webhooks-page">
    <div class="webhooks-content">
      <div class="page-top">
        <a-button v-if="sidebarCollapsed" type="text" class="expand-sidebar" :aria-label="t('base.expandSidebar')" @click="emit('expandSidebar')">
          <template #icon><PanelLeftOpen :size="18" /></template>
        </a-button>
        <PageHeader :title="t('webhookPage.title')" :description="t('webhookPage.description')">
          <template #extra>
            <a-button type="primary" :disabled="loading || !!loadError" @click="create">
              <template #icon><Plus :size="16" /></template>
              {{ t('webhookPage.create') }}
            </a-button>
          </template>
        </PageHeader>
      </div>

      <a-alert v-for="webhook in disabled" :key="webhook.uid" type="error" class="disabled-alert" :title="t('webhookPage.disabledTitle')">
        {{ t('webhookPage.disabledContent', { url: webhook.url, time: formatTime(webhook.disabledAt) }) }}
        <template #action>
          <a-space>
            <a-button size="small" @click="showDeliveries(webhook)">{{ t('webhookPage.deliveries.title') }}</a-button>
            <a-button size="small" type="primary" @click="askResume(webhook)">{{ t('webhookPage.resume') }}</a-button>
          </a-space>
        </template>
      </a-alert>

      <a-result v-if="loadError" status="error" :title="t('webhookPage.loadFailed')" :subtitle="loadError">
        <template #extra><a-button @click="load">{{ t('common.retry') }}</a-button></template>
      </a-result>

      <SettingsSection v-else flush>
        <a-table
          v-if="loading || webhooks.length"
          :columns="columns"
          :data="webhooks"
          :loading="loading"
          row-key="uid"
          :bordered="false"
          :pagination="false"
          :scroll="{ x: 1050 }"
          class="webhooks-table"
        >
          <template #endpoint="{ record }">
            <div class="endpoint">
              <span class="name ellipsis">{{ record.description || webhookHost(record.url) }}</span>
              <span class="text-desc mono ellipsis" :title="record.url">{{ record.url }}</span>
              <span class="text-desc mono">{{ record.secretPrefix }}…</span>
            </div>
          </template>
          <template #events="{ record }">
            <span v-if="!record.eventTypes.length">{{ t('webhookPage.allEvents') }}</span>
            <a-space v-else :size="4" wrap>
              <a-tag v-for="type in record.eventTypes" :key="type" size="small">{{ eventTypeLabel(t, type) }}</a-tag>
            </a-space>
          </template>
          <template #tables="{ record }">
            <span v-if="!record.tableUIDs.length">{{ t('webhookPage.allTables') }}</span>
            <a-space v-else :size="4" wrap>
              <a-tag v-for="uid in record.tableUIDs" :key="uid" size="small">{{ tableName(uid) }}</a-tag>
            </a-space>
            <div v-if="record.botId" class="text-desc status-note">{{ t('webhookPage.form.bot') }} · {{ userName(record.botId) }}</div>
          </template>
          <template #status="{ record }">
            <a-tag :color="webhookStatusColor(record.status)">{{ statusLabel(t, record.status) }}</a-tag>
            <div v-if="record.status === 'failing'" class="text-desc status-note">
              {{ t('webhookPage.failingNote', { n: record.failureCount, time: formatTime(record.nextAttemptAt) }) }}
            </div>
          </template>
          <template #last="{ record }">
            <div>{{ formatTime(record.lastDeliveryAt) }}</div>
            <div v-if="record.lastStatusCode" class="text-desc mono">{{ record.lastStatusCode }}</div>
          </template>
          <template #actions="{ record }">
            <a-space :size="0" wrap>
              <a-button type="text" size="small" @click="showDeliveries(record as Webhook)">{{ t('webhookPage.deliveries.title') }}</a-button>
              <a-button type="text" size="small" @click="edit(record as Webhook)">{{ t('common.edit') }}</a-button>
              <a-dropdown trigger="click" position="br">
                <a-button type="text" size="small" :loading="busy === record.uid">{{ t('webhookPage.more') }}</a-button>
                <template #content>
                  <a-doption @click="sendTest(record as Webhook)">{{ t('webhookPage.sendTest') }}</a-doption>
                  <a-doption v-if="canResume(record.status)" @click="askResume(record as Webhook)">{{ t('webhookPage.resume') }}</a-doption>
                  <a-doption v-else @click="pause(record as Webhook)">{{ t('webhookPage.pause') }}</a-doption>
                  <a-doption @click="regenerate(record as Webhook)">{{ t('webhookPage.regenerate') }}</a-doption>
                  <a-doption class="danger" @click="remove(record as Webhook)">{{ t('common.delete') }}</a-doption>
                </template>
              </a-dropdown>
            </a-space>
          </template>
        </a-table>

        <div v-else class="empty">
          <StateIllustration name="feature-upgrade" :width="160" />
          <div class="empty-title">{{ t('webhookPage.empty') }}</div>
          <div class="text-desc empty-description">{{ t('webhookPage.emptyDescription') }}</div>
          <a-button type="primary" @click="create">
            <template #icon><Plus :size="16" /></template>
            {{ t('webhookPage.create') }}
          </a-button>
        </div>
      </SettingsSection>
    </div>

    <WebhookFormModal v-model:visible="formVisible" :project-uid="projectUid" :webhook="editing" :tables="tables" @saved="replace" />
    <WebhookDeliveriesDrawer v-model:visible="deliveriesVisible" :project-uid="projectUid" :webhook="inspecting" @delivered="load" />

    <a-modal
      :visible="!!resuming"
      :title="t('webhookPage.resumeTitle')"
      title-align="start"
      :ok-text="t('webhookPage.resume')"
      :ok-loading="!!busy"
      unmount-on-close
      @ok="confirmResume"
      @cancel="resuming = null"
    >
      <p>{{ t('webhookPage.resumeContent') }}</p>
      <a-checkbox v-model="skipBacklog">{{ t('webhookPage.skipBacklog') }}</a-checkbox>
      <div class="text-desc skip-help">{{ t('webhookPage.skipBacklogHelp') }}</div>
    </a-modal>

    <a-modal
      :visible="secretVisible"
      :title="t('webhookPage.secretTitle')"
      title-align="start"
      :mask-closable="false"
      :esc-to-close="false"
      unmount-on-close
      @cancel="requestClose"
    >
      <TokenSecret v-model:copied="copied" :secret="secret" :warning="t('webhookPage.secretWarning')" />
      <template #footer>
        <a-button type="primary" @click="requestClose">{{ t('accessToken.savedClose') }}</a-button>
      </template>
    </a-modal>
  </section>
</template>

<style scoped>
.webhooks-page {
  flex: 1;
  min-height: 0;
  overflow: auto;
  background: var(--bg-base);
}
.webhooks-content {
  max-width: 1200px;
  margin: 0 auto;
  padding: 24px 32px 48px;
}
.page-top {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}
.page-top :deep(.page-header) {
  flex: 1;
  min-width: 0;
}
.expand-sidebar {
  flex: none;
  margin-top: 2px;
  color: var(--text-caption);
}
.disabled-alert {
  margin-bottom: 16px;
}
.endpoint {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.name {
  color: var(--text-title);
  font-weight: 500;
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}
.ellipsis {
  max-width: 230px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.status-note {
  margin-top: 4px;
}
.webhooks-table :deep(> .arco-spin) {
  height: auto;
}
.webhooks-table :deep(.arco-table-th) {
  background: var(--bg-base);
}
.danger {
  color: rgb(var(--danger-6));
}
.skip-help {
  margin-top: 4px;
  padding-left: 24px;
}
.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 56px 24px;
  text-align: center;
}
.empty-title {
  font-size: 15px;
  font-weight: 500;
  color: var(--text-title);
}
.empty-description {
  max-width: 460px;
  margin-bottom: 12px;
}
@media (max-width: 768px) {
  .webhooks-content {
    padding: 16px 16px 40px;
  }
}
</style>
