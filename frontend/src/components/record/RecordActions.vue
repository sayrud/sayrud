<script setup lang="ts">
import { computed } from 'vue'

import { actionIcon } from '@/components/record/actionIcons'
import { useRecordActions } from '@/composables/useRecordActions'
import type { SLRecord } from '@/types/bitable'

/** The buttons asking the bots and the workflows for something about the record. */
const props = defineProps<{ record: SLRecord; /** Only the icons, for the cards. */ compact?: boolean }>()
const { available, isRequested, run } = useRecordActions()

const actions = computed(() => available(props.record))
</script>

<template>
  <div v-if="actions.length" class="actions" :class="{ compact }" @click.stop>
    <a-button
      v-for="item in actions"
      :key="item.field.uid + item.action.uid"
      :type="compact ? 'text' : 'secondary'"
      size="mini"
      :class="{ 'btn-muted': compact }"
      :title="compact ? item.action.name : undefined"
      :aria-label="item.action.name"
      :disabled="isRequested(record, item)"
      @click="run(record, item)"
    >
      <template #icon><component :is="actionIcon(item.action.icon)" :size="14" /></template>
      <template v-if="!compact" #default>{{ item.action.name }}</template>
    </a-button>
  </div>
</template>

<style scoped>
.actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.actions.compact {
  gap: 0;
}
</style>
