<script setup lang="ts">
import { Hourglass } from '@lucide/vue'
import dayjs from 'dayjs'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useBaseStore } from '@/stores/base'
import type { RecordRequest } from '@/types/bitable'
import { writerName } from '@/utils/directory'

/** Tells what has been asked for the record and not been answered yet. */
const props = defineProps<{ request: RecordRequest; /** Only the icon, for the rows. */ compact?: boolean }>()
const { t } = useI18n()
const store = useBaseStore()

/** Nobody answers a request about a deleted field any more. */
const field = computed(() => store.fields.find((f) => f.uid === props.request.fieldUID))
const label = computed(() => t(props.request.actionUID ? 'recordAction.requested' : 'recordAction.requestedValue', { name: props.request.name }))
const hint = computed(() =>
  t('recordAction.requestedBy', { name: writerName(props.request.by) || t('member.unknown'), time: dayjs(props.request.createdAt).format('MM/DD HH:mm') }),
)
</script>

<template>
  <span v-if="field" class="request-mark" :class="{ compact }" :title="compact ? `${label}\n${hint}` : hint" :aria-label="label">
    <Hourglass :size="compact ? 13 : 12" class="icon" />
    <span v-if="!compact" class="ellipsis">{{ label }}</span>
  </span>
</template>

<style scoped>
.request-mark {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  height: 22px;
  padding: 0 8px;
  border-radius: 11px;
  color: rgb(var(--arcoblue-7));
  background: rgb(var(--arcoblue-1));
  font-size: 12px;
}
.request-mark.compact {
  justify-content: center;
  width: 22px;
  padding: 0;
}
.icon {
  flex: none;
}
</style>
