<script setup lang="ts">
import { Inbox } from '@lucide/vue'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { useAuthStore } from '@/stores/auth'
import { useInboxStore } from '@/stores/inbox'

const { t } = useI18n()
const auth = useAuthStore()
const inbox = useInboxStore()

const hovered = ref(false)
</script>

<template>
  <a-badge v-if="auth.user" :count="inbox.count" :max-count="99" :offset="[-2, 3]" class="inbox-badge">
    <!-- It would cover the open drawer. -->
    <a-tooltip :popup-visible="hovered && !inbox.drawer" :content="t('inbox.title')" position="bottom" mini @popup-visible-change="hovered = $event">
      <button
        class="icon-btn"
        :class="{ active: inbox.drawer }"
        :aria-label="t('inbox.title')"
        :aria-expanded="inbox.drawer"
        @mouseleave="hovered = false"
        @click="inbox.drawer = !inbox.drawer"
      >
        <Inbox :size="16" />
      </button>
    </a-tooltip>
  </a-badge>
</template>

<style scoped>
.inbox-badge {
  flex: none;
}
/* Small enough to leave the icon in sight, which takes the clicks on the number as well. */
.inbox-badge :deep(.arco-badge-number) {
  min-width: 14px;
  height: 14px;
  padding: 0 3px;
  box-shadow: 0 0 0 1px var(--bg-body);
  font-size: 10px;
  line-height: 14px;
  pointer-events: none;
}
</style>
