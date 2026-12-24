<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { webhooksApi, type Webhook } from '@/api/webhooks'
import TokenSecret from '@/components/tokens/TokenSecret.vue'
import { useSecretGuard } from '@/composables/useSecretGuard'
import { memberChoices, userName } from '@/utils/directory'
import {
  SIGNATURE_FORMAT,
  VERIFY_SAMPLE,
  WEBHOOK_DESCRIPTION_MAX,
  WEBHOOK_EVENT_TYPES,
  isValidWebhookURL,
  normalizeEventTypes,
  selectedEventTypes,
} from '@/utils/webhooks'

import { eventTypeLabel } from './webhookLabels'

/** Creates or edits a webhook; after creating, the secret is shown once in the same dialog. */
const props = defineProps<{ projectUid: string; webhook: Webhook | null; tables: { uid: string; name: string }[] }>()
const visible = defineModel<boolean>('visible', { required: true })
const emit = defineEmits<{ saved: [webhook: Webhook] }>()
const { t } = useI18n()

const form = reactive({ url: '', description: '', eventTypes: [] as string[], tableUIDs: [] as string[], botId: undefined as number | undefined })
const saving = ref(false)
const secret = ref('')
const { copied, requestClose } = useSecretGuard(secret, () => (visible.value = false))

watch(visible, (open) => {
  if (!open) return
  secret.value = ''
  copied.value = false
  form.url = props.webhook?.url ?? ''
  form.description = props.webhook?.description ?? ''
  form.eventTypes = selectedEventTypes(props.webhook?.eventTypes ?? [])
  form.tableUIDs = [...(props.webhook?.tableUIDs ?? [])]
  form.botId = props.webhook?.botId || undefined
}, { immediate: true })

const urlError = computed(() => (form.url.trim() && !isValidWebhookURL(form.url) ? t('webhookPage.form.urlInvalid') : ''))
const valid = computed(() => isValidWebhookURL(form.url) && form.description.length <= WEBHOOK_DESCRIPTION_MAX && form.eventTypes.length > 0)
const tableOptions = computed(() => {
  const known = props.tables.map((table) => ({ value: table.uid, label: table.name }))
  const missing = form.tableUIDs.filter((uid) => !props.tables.some((table) => table.uid === uid)).map((uid) => ({ value: uid, label: t('webhookPage.deletedTable') }))
  return [...known, ...missing]
})

/** The bots of the project, and the one chosen even if it has left. */
const botOptions = computed(() => {
  const bots = memberChoices({ botsOnly: true }).map((bot) => ({ value: bot.id, label: bot.userName }))
  if (form.botId && !bots.some((bot) => bot.value === form.botId)) bots.push({ value: form.botId, label: userName(form.botId) })
  return bots
})

async function save() {
  if (!valid.value || saving.value) return
  saving.value = true
  const data = {
    url: form.url.trim(),
    description: form.description.trim(),
    eventTypes: normalizeEventTypes(form.eventTypes),
    tableUIDs: form.tableUIDs,
    botId: form.botId,
  }
  try {
    if (props.webhook) {
      const saved = await webhooksApi.update(props.projectUid, props.webhook.uid, data)
      emit('saved', saved)
      Message.success(t('common.saved'))
      visible.value = false
    } else {
      const created = await webhooksApi.create(props.projectUid, data)
      emit('saved', created.webhook)
      secret.value = created.secret
    }
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <a-modal
    :visible="visible"
    :title="secret ? t('webhookPage.secretTitle') : webhook ? t('webhookPage.form.editTitle') : t('webhookPage.form.createTitle')"
    width="min(620px, 100vw)"
    title-align="start"
    :mask-closable="!secret"
    :esc-to-close="!secret"
    unmount-on-close
    @cancel="requestClose"
  >
    <template v-if="secret">
      <TokenSecret v-model:copied="copied" :secret="secret" :warning="t('webhookPage.secretWarning')" />
      <a-collapse class="verify-help" :bordered="false">
        <a-collapse-item key="verify" :header="t('webhookPage.verify.title')">
          <p class="text-desc">{{ t('webhookPage.verify.intro') }}</p>
          <pre class="code">{{ SIGNATURE_FORMAT }}</pre>
          <ul class="text-desc verify-rules">
            <li>{{ t('webhookPage.verify.rawBody') }}</li>
            <li>{{ t('webhookPage.verify.tolerance') }}</li>
            <li>{{ t('webhookPage.verify.dedupe') }}</li>
            <li>{{ t('webhookPage.verify.retries') }}</li>
          </ul>
          <pre class="code">{{ VERIFY_SAMPLE }}</pre>
        </a-collapse-item>
      </a-collapse>
    </template>
    <a-form v-else :model="form" layout="vertical" @submit-success="save">
      <a-form-item field="url" :label="t('webhookPage.form.url')" required :validate-status="urlError ? 'error' : undefined" :help="urlError || t('webhookPage.form.urlHelp')">
        <a-input v-model="form.url" :placeholder="t('webhookPage.form.urlPlaceholder')" :max-length="2048" allow-clear />
      </a-form-item>
      <a-form-item field="description" :label="t('webhookPage.form.description')">
        <a-input v-model="form.description" :max-length="WEBHOOK_DESCRIPTION_MAX" show-word-limit allow-clear />
      </a-form-item>
      <a-form-item field="eventTypes" :label="t('webhookPage.form.eventTypes')" :help="form.eventTypes.length === WEBHOOK_EVENT_TYPES.length ? t('webhookPage.form.allEventsHelp') : undefined">
        <a-checkbox-group v-model="form.eventTypes" class="event-types">
          <a-checkbox v-for="type in WEBHOOK_EVENT_TYPES" :key="type" :value="type">{{ eventTypeLabel(t, type) }}</a-checkbox>
        </a-checkbox-group>
      </a-form-item>
      <a-form-item field="tableUIDs" :label="t('webhookPage.form.tables')" :help="t('webhookPage.form.tablesHelp')">
        <a-select v-model="form.tableUIDs" :options="tableOptions" multiple allow-clear :placeholder="t('webhookPage.allTables')" />
      </a-form-item>
      <a-form-item v-if="botOptions.length" field="botId" :label="t('webhookPage.form.bot')" :help="t('webhookPage.form.botHelp')">
        <a-select v-model="form.botId" :options="botOptions" allow-clear :placeholder="t('webhookPage.form.allBots')" />
      </a-form-item>
    </a-form>
    <template #footer>
      <template v-if="secret">
        <a-button type="primary" @click="requestClose">{{ t('accessToken.savedClose') }}</a-button>
      </template>
      <template v-else>
        <a-button @click="visible = false">{{ t('common.cancel') }}</a-button>
        <a-button type="primary" :loading="saving" :disabled="!valid" @click="save">{{ webhook ? t('common.save') : t('webhookPage.create') }}</a-button>
      </template>
    </template>
  </a-modal>
</template>

<style scoped>
.event-types {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 8px;
}
.verify-help {
  margin-top: 16px;
}
.verify-rules {
  margin: 8px 0;
  padding-left: 20px;
}
.code {
  margin: 8px 0;
  padding: 10px 12px;
  overflow-x: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre;
  background: var(--color-fill-2);
  border-radius: 4px;
}
</style>
