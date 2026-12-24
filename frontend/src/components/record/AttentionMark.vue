<script setup lang="ts">
import { CircleHelp } from '@lucide/vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import UserAvatar from '@/components/common/UserAvatar.vue'
import type { RecordAttention } from '@/types/bitable'
import { askedNames } from '@/utils/attention'
import { userOf } from '@/utils/directory'

/** Tells that the record has a pending question, and who is asked. */
const props = defineProps<{ attention: RecordAttention; /** Only the icon, for the rows. */ compact?: boolean }>()
const { t } = useI18n()

const names = computed(() => askedNames(props.attention.askedUserIds))
const hint = computed(() => (names.value ? t('attention.waitingFor', { names: names.value }) : t('attention.pending')))
const asked = computed(() => props.attention.askedUserIds.flatMap((id) => userOf(id)?.user ?? []).slice(0, 3))
</script>

<template>
  <button class="attention-mark" :class="{ compact }" :title="hint" :aria-label="hint">
    <CircleHelp :size="compact ? 13 : 12" />
    <template v-if="!compact">
      {{ t('attention.pending') }}
      <UserAvatar v-for="u in asked" :key="u.id" :name="u.userName" :color="u.color" :avatar-url="u.avatarUrl" :bot="!!u.isBot" :size="16" />
    </template>
  </button>
</template>

<style scoped>
.attention-mark {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
  border: none;
  border-radius: 11px;
  color: rgb(var(--orange-7));
  background: rgb(var(--orange-1));
  font-size: 12px;
  cursor: pointer;
}
.attention-mark:hover {
  background: rgb(var(--orange-2));
}
.attention-mark.compact {
  justify-content: center;
  width: 22px;
  padding: 0;
}
</style>
