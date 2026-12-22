<script setup lang="ts">
import { Message, type TableColumnData } from '@arco-design/web-vue'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { webhooksApi, type Webhook, type WebhookDelivery } from '@/api/webhooks'

import { deliveryStatusLabel, eventTypeLabel, triggerLabel } from './webhookLabels'

/** The deliveries of a webhook, the newest first, with retries and tests. */
const props = defineProps<{ projectUid: string; webhook: Webhook | null }>()
const visible = defineModel<boolean>('visible', { required: true })
const emit = defineEmits<{ delivered: [] }>()
const { t } = useI18n()

const items = ref<WebhookDelivery[]>([])
const cursor = ref(0)
const loading = ref(false)
const loadError = ref('')
const testing = ref(false)
const retrying = ref(0)
const bodies = ref<Record<number, string | undefined>>({})
const expanded = ref<number[]>([])
let request = 0

const columns = computed<TableColumnData[]>(() => [
  { title: t('webhookPage.deliveries.time'), slotName: 'time', width: 175 },
  { title: t('webhookPage.deliveries.event'), slotName: 'event', width: 220 },
  { title: t('webhookPage.deliveries.trigger'), slotName: 'trigger', width: 110 },
  { title: t('webhookPage.deliveries.result'), slotName: 'result', width: 200 },
  { title: t('webhookPage.deliveries.duration'), slotName: 'duration', width: 90 },
  { title: t('common.actions'), slotName: 'actions', width: 80, fixed: 'right' },
])

async function load(more = false) {
  if (!props.webhook) return
  const current = ++request
  loading.value = true
  loadError.value = ''
  try {
    const page = await webhooksApi.deliveries(props.projectUid, props.webhook.uid, more ? cursor.value : 0)
    if (current !== request) return
    items.value = more ? [...items.value, ...page.items] : page.items
    cursor.value = page.nextCursor
  } catch (e) {
    if (current === request) loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (current === request) loading.value = false
  }
}

watch(visible, (open) => {
  if (!open) return
  items.value = []
  cursor.value = 0
  bodies.value = {}
  expanded.value = []
  load()
}, { immediate: true })

/** Loads the response body of an expanded delivery. */
async function expand(keys: (string | number)[]) {
  expanded.value = keys.map(Number)
  for (const id of expanded.value) {
    if (id in bodies.value || !props.webhook) continue
    bodies.value[id] = undefined
    try {
      const delivery = await webhooksApi.delivery(props.projectUid, props.webhook.uid, id)
      bodies.value[id] = delivery.responseBody ?? ''
    } catch (e) {
      bodies.value[id] = e instanceof Error ? e.message : String(e)
    }
  }
}

function prepend(delivery: WebhookDelivery) {
  items.value = [delivery, ...items.value]
  if (delivery.responseBody !== undefined) bodies.value[delivery.id] = delivery.responseBody
  emit('delivered')
}

async function test() {
  if (!props.webhook || testing.value) return
  testing.value = true
  try {
    const delivery = await webhooksApi.test(props.projectUid, props.webhook.uid)
    prepend(delivery)
    if (delivery.status === 'succeeded') Message.success(t('webhookPage.deliveries.testSucceeded'))
    else Message.warning(t('webhookPage.deliveries.testFailed', { error: delivery.error }))
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    testing.value = false
  }
}

async function retry(delivery: WebhookDelivery) {
  if (!props.webhook || retrying.value) return
  retrying.value = delivery.id
  try {
    const result = await webhooksApi.retry(props.projectUid, props.webhook.uid, delivery.id)
    prepend(result)
    if (result.status === 'succeeded') Message.success(t('webhookPage.deliveries.retrySucceeded'))
    else Message.warning(t('webhookPage.deliveries.retryFailed', { error: result.error }))
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    retrying.value = 0
  }
}

const formatTime = (time: string) => dayjs(time).format('YYYY-MM-DD HH:mm:ss')
</script>

<template>
  <a-drawer v-model:visible="visible" width="min(920px, 100vw)" :title="t('webhookPage.deliveries.title')" :footer="false" unmount-on-close>
    <div class="toolbar">
      <span class="text-desc">{{ t('webhookPage.deliveries.description') }}</span>
      <a-space>
        <a-button :loading="loading && !items.length" @click="load()">{{ t('webhookPage.deliveries.refresh') }}</a-button>
        <a-button type="primary" :loading="testing" @click="test">{{ t('webhookPage.sendTest') }}</a-button>
      </a-space>
    </div>
    <a-alert v-if="loadError" type="error" class="load-error">{{ loadError }}</a-alert>
    <a-table
      :columns="columns"
      :data="items"
      :loading="loading && !items.length"
      row-key="id"
      :bordered="false"
      :pagination="false"
      :scroll="{ x: 875 }"
      :expandable="{ width: 36 }"
      :expanded-keys="expanded"
      @expanded-change="expand"
    >
      <template #time="{ record }"><span class="nowrap">{{ formatTime(record.createdAt) }}</span></template>
      <template #event="{ record }">
        <div v-if="record.eventId">
          <div>{{ eventTypeLabel(t, record.eventType) }}</div>
          <div class="text-desc mono ellipsis" :title="record.eventId">{{ record.eventId }}</div>
        </div>
        <span v-else class="text-desc">—</span>
      </template>
      <template #trigger="{ record }">
        {{ triggerLabel(t, record.trigger) }}<span v-if="record.attempt" class="text-desc"> · {{ t('webhookPage.deliveries.attempt', { n: record.attempt }) }}</span>
      </template>
      <template #result="{ record }">
        <a-space :size="6" wrap>
          <a-tag :color="record.status === 'succeeded' ? 'green' : record.status === 'skipped' ? 'gray' : 'red'">{{ deliveryStatusLabel(t, record.status) }}</a-tag>
          <span v-if="record.statusCode" class="mono">{{ record.statusCode }}</span>
        </a-space>
        <div v-if="record.error" class="text-desc error-text" :title="record.error">{{ record.error }}</div>
      </template>
      <template #duration="{ record }">{{ record.status === 'skipped' ? '—' : t('webhookPage.deliveries.ms', { n: record.durationMs }) }}</template>
      <template #actions="{ record }">
        <a-button v-if="record.eventId && record.trigger !== 'test'" type="text" size="small" :loading="retrying === record.id" :disabled="!!retrying" @click="retry(record as WebhookDelivery)">
          {{ t('webhookPage.deliveries.retry') }}
        </a-button>
      </template>
      <template #expand-row="{ record }">
        <div class="response">
          <div class="text-desc">{{ t('webhookPage.deliveries.responseBody') }}</div>
          <a-spin v-if="bodies[record.id] === undefined" :size="16" />
          <pre v-else-if="bodies[record.id]" class="code">{{ bodies[record.id] }}</pre>
          <span v-else class="text-desc">{{ t('webhookPage.deliveries.emptyBody') }}</span>
        </div>
      </template>
      <template #empty>
        <a-empty :description="t('webhookPage.deliveries.empty')" />
      </template>
    </a-table>
    <div v-if="cursor" class="more">
      <a-button :loading="loading && !!items.length" @click="load(true)">{{ t('webhookPage.deliveries.more') }}</a-button>
    </div>
  </a-drawer>
</template>

<style scoped>
.toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 16px;
}
.nowrap {
  white-space: nowrap;
}
.load-error {
  margin-bottom: 16px;
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}
.ellipsis {
  max-width: 200px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.error-text {
  display: -webkit-box;
  margin-top: 4px;
  overflow: hidden;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  word-break: break-word;
}
.response {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.code {
  max-height: 240px;
  margin: 0;
  padding: 10px 12px;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-all;
  background: var(--color-fill-2);
  border-radius: 4px;
}
.more {
  display: flex;
  justify-content: center;
  padding: 16px;
}
</style>
