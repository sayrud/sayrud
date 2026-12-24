<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { accountApi, type UserSettings } from '@/api/account'
import type { NotificationType } from '@/api/inbox'
import SettingRow from '@/components/console/SettingRow.vue'
import SettingsSection from '@/components/console/SettingsSection.vue'
import { useSiteStore } from '@/stores/site'
import { notificationTypes } from '@/utils/inbox'

type Settings = UserSettings['notifications']

const { t } = useI18n()
const site = useSiteStore()

const frequencies = computed<{ value: Settings['emailFrequency']; label: string }[]>(() => [
  { value: 'soon', label: t('inbox.soon') },
  { value: 'hourly', label: t('inbox.hourly') },
  { value: 'daily', label: t('inbox.daily') },
  { value: 'never', label: t('inbox.never') },
])
const settings = ref<Settings>()
const saving = ref(false)

const showError = (e: unknown) => Message.error(e instanceof Error ? e.message : String(e))

/** Saves at once like the other preferences, and goes back if it fails. */
async function save(next: Settings) {
  const previous = settings.value
  settings.value = next
  saving.value = true
  try {
    settings.value = (await accountApi.saveSettings({ notifications: next })).notifications
  } catch (e) {
    settings.value = previous
    showError(e)
  } finally {
    saving.value = false
  }
}

function toggle(list: 'muted' | 'noEmail', type: NotificationType, on: unknown) {
  if (!settings.value) return
  const others = settings.value[list].filter((x) => x !== type)
  void save({ ...settings.value, [list]: on ? others : [...others, type] })
}

onMounted(async () => {
  try {
    settings.value = (await accountApi.settings()).notifications
  } catch (e) {
    showError(e)
  }
})
void site.ensureLoaded()
</script>

<template>
  <SettingsSection :title="t('inbox.notifications')" :description="t('inbox.notificationsDescription')">
    <template v-if="settings">
      <SettingRow v-for="{ type, label } in notificationTypes()" :key="type" :label="label">
        <template #action>
          <a-checkbox :model-value="!settings.muted.includes(type)" :disabled="saving" @change="(on) => toggle('muted', type, on)">{{ t('inbox.title') }}</a-checkbox>
          <a-checkbox
            v-if="site.info.emailNotifications && settings.emailFrequency !== 'never'"
            :model-value="!settings.muted.includes(type) && !settings.noEmail.includes(type)"
            :disabled="saving || settings.muted.includes(type)"
            @change="(on) => toggle('noEmail', type, on)"
          >
            {{ t('inbox.email') }}
          </a-checkbox>
        </template>
      </SettingRow>
      <SettingRow v-if="site.info.emailNotifications" :label="t('inbox.frequency')" :description="t('inbox.frequencyDescription')">
        <template #action>
          <a-select
            :model-value="settings.emailFrequency"
            :options="frequencies"
            :aria-label="t('inbox.frequency')"
            :disabled="saving"
            class="frequency"
            @change="(v) => save({ ...settings!, emailFrequency: v as Settings['emailFrequency'] })"
          />
        </template>
      </SettingRow>
    </template>
  </SettingsSection>
</template>

<style scoped>
.frequency {
  width: 200px;
}
</style>
