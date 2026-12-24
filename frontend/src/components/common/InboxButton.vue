<script setup lang="ts">
import { Inbox } from '@lucide/vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { useAuthStore } from '@/stores/auth'
import { useInboxStore } from '@/stores/inbox'

const { t } = useI18n()
const router = useRouter()
const auth = useAuthStore()
const inbox = useInboxStore()
</script>

<template>
  <a-badge v-if="auth.user" :count="inbox.count" :max-count="99" :offset="[-2, 5]" class="inbox-badge">
    <button class="icon-btn" :title="t('inbox.title')" :aria-label="t('inbox.title')" @click="router.push({ name: 'inbox' })"><Inbox :size="18" /></button>
  </a-badge>
</template>

<style scoped>
.inbox-badge {
  flex: none;
}
/* Small enough to leave the icon in sight, which takes the clicks on the number as well. */
.inbox-badge :deep(.arco-badge-number) {
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  font-size: 11px;
  line-height: 16px;
  pointer-events: none;
}
</style>
