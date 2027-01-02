<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { adminApi, type AdminMailSettings, type UpdateMailSettings } from '@/api/admin'
import PageHeader from '@/components/console/PageHeader.vue'
import SaveBar from '@/components/console/SaveBar.vue'
import SettingRow from '@/components/console/SettingRow.vue'
import SettingsSection from '@/components/console/SettingsSection.vue'
import { useAuthStore } from '@/stores/auth'
import { useSiteStore } from '@/stores/site'

const { t } = useI18n()
const router = useRouter()
const auth = useAuthStore()
const site = useSiteStore()

const FIELDS = ['enabled', 'host', 'port', 'security', 'username', 'fromAddress', 'fromName'] as const
/** The usual ports of the encryptions, which replace each other when switching. */
const PORTS: Record<UpdateMailSettings['security'], number> = { starttls: 587, tls: 465, none: 25 }

const original = ref<AdminMailSettings | null>(null)
const draft = reactive<Required<UpdateMailSettings>>({
  enabled: false, host: '', port: 587, security: 'starttls', username: '', password: '', clearPassword: false, fromAddress: '', fromName: '',
})
const loading = ref(true)
const saving = ref(false)
const testing = ref(false)
const testResult = ref<{ error?: string } | null>(null)

const securities = computed(() => [
  { value: 'starttls', label: 'STARTTLS' },
  { value: 'tls', label: 'SSL / TLS' },
  { value: 'none', label: t('mailPage.securityNone') },
])
const dirty = computed(() => !!original.value && (FIELDS.some((f) => draft[f] !== original.value![f]) || !!draft.password || draft.clearPassword))
// The saved password is never sent to another server.
const serverChanged = computed(() => !!original.value && draft.host.trim() !== original.value.host)
const clearSaved = computed(() => draft.clearPassword || (!!original.value?.passwordSet && serverChanged.value))

function reset() {
  if (!original.value) return
  for (const f of FIELDS) Object.assign(draft, { [f]: original.value[f] })
  Object.assign(draft, { password: '', clearPassword: false })
  testResult.value = null
}

function selectSecurity(value: unknown) {
  const next = value as UpdateMailSettings['security']
  if (draft.port === PORTS[draft.security]) draft.port = PORTS[next]
  draft.security = next
}

const body = (): UpdateMailSettings => ({ ...draft, password: draft.password || undefined, clearPassword: (clearSaved.value && !draft.password) || undefined })

async function save() {
  saving.value = true
  try {
    original.value = await adminApi.saveMailSettings(body())
    reset()
    Message.success(t('common.saved'))
    void site.refresh()
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    saving.value = false
  }
}

async function test() {
  testing.value = true
  testResult.value = null
  try {
    await adminApi.testMailSettings(body())
    testResult.value = {}
  } catch (e) {
    testResult.value = { error: e instanceof Error ? e.message : String(e) }
  } finally {
    testing.value = false
  }
}

onMounted(async () => {
  try {
    original.value = await adminApi.mailSettings()
    reset()
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <div>
    <PageHeader :title="t('mailPage.title')" :description="t('mailPage.description')" />

    <a-alert v-if="original && !original.secretsReady" type="warning" class="alert">{{ t('mailPage.secretsMissing') }}</a-alert>
    <a-alert v-if="original && !original.externalURLSet" type="warning" class="alert">
      {{ t('mailPage.externalURLMissing') }}
      <template #action><a-button size="small" @click="router.push({ name: 'admin-site' })">{{ t('mailPage.externalURLSet') }}</a-button></template>
    </a-alert>

    <a-spin :loading="loading" class="spin">
      <SettingsSection :title="t('mailPage.server')">
        <SettingRow :label="t('mailPage.enabled')" :description="t('mailPage.enabledDescription')">
          <template #action><a-switch v-model="draft.enabled" :aria-label="t('mailPage.enabled')" /></template>
        </SettingRow>
        <SettingRow :label="t('mailPage.host')">
          <a-input v-model="draft.host" :max-length="255" :input-attrs="{ 'aria-label': t('mailPage.host') }" class="input" />
        </SettingRow>
        <SettingRow :label="t('mailPage.security')">
          <a-select :model-value="draft.security" :options="securities" :aria-label="t('mailPage.security')" class="input" @change="selectSecurity" />
        </SettingRow>
        <SettingRow :label="t('mailPage.port')">
          <a-input-number v-model="draft.port" :min="1" :max="65535" :precision="0" :input-attrs="{ 'aria-label': t('mailPage.port') }" class="num" />
        </SettingRow>
        <SettingRow :label="t('mailPage.username')">
          <a-input v-model="draft.username" :max-length="255" autocomplete="off" :placeholder="t('mailPage.optional')" class="input" />
        </SettingRow>
        <SettingRow :label="t('mailPage.password')">
          <div class="password">
            <a-input-password
              v-model="draft.password"
              :placeholder="original?.passwordSet && !clearSaved ? t('mailPage.passwordKeep') : t('mailPage.optional')"
              autocomplete="new-password"
              class="input"
            />
            <a-button v-if="original?.passwordSet && !draft.password && !serverChanged" size="small" type="text" :status="draft.clearPassword ? 'normal' : 'danger'" @click="draft.clearPassword = !draft.clearPassword">
              {{ draft.clearPassword ? t('admin.ai.keepAPIKey') : t('admin.ai.clearAPIKey') }}
            </a-button>
          </div>
        </SettingRow>
        <SettingRow :label="t('mailPage.fromAddress')">
          <a-input v-model="draft.fromAddress" :max-length="255" :input-attrs="{ 'aria-label': t('mailPage.fromAddress') }" class="input" />
        </SettingRow>
        <SettingRow :label="t('mailPage.fromName')">
          <a-input v-model="draft.fromName" :max-length="255" :placeholder="t('mailPage.optional')" class="input" />
        </SettingRow>
      </SettingsSection>

      <SettingsSection :title="t('admin.ai.test')">
        <SettingRow :label="t('mailPage.test')" :description="t('mailPage.testDescription', { email: auth.user?.email ?? '' })">
          <template #action>
            <a-button :loading="testing" :disabled="!draft.host.trim() || !draft.fromAddress.trim()" @click="test">{{ t('mailPage.testRun') }}</a-button>
          </template>
        </SettingRow>
        <a-alert v-if="testResult" :type="testResult.error ? 'error' : 'success'" class="result">{{ testResult.error || t('mailPage.testSent') }}</a-alert>
      </SettingsSection>

      <SaveBar :dirty="dirty" :saving="saving" @save="save" @reset="reset" />
    </a-spin>
  </div>
</template>

<style scoped>
.spin {
  display: block;
}
.alert {
  margin-bottom: 16px;
}
:deep(.input) {
  max-width: 360px;
}
.num {
  width: 160px;
}
.password {
  display: flex;
  align-items: center;
  gap: 8px;
}
.result {
  margin-bottom: 16px;
}
</style>
