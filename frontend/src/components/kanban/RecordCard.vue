<script setup lang="ts">
import { MessageSquare } from '@lucide/vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import CellDisplay from '@/components/cell/CellDisplay.vue'
import AttentionMark from '@/components/record/AttentionMark.vue'
import { useBaseStore } from '@/stores/base'
import type { SLField, SLRecord } from '@/types/bitable'
import { cellValue, isEmptyValue } from '@/utils/format'
import { recordTitle } from '@/utils/recordTitle'

const { t } = useI18n()

const props = withDefaults(defineProps<{ record: SLRecord; fields: SLField[]; maxFields?: number; showEmpty?: boolean }>(), {
  maxFields: 6,
  showEmpty: false,
})
/** Opens the record, with the comments in front for its question. */
defineEmits<{ open: [comments?: boolean] }>()

const store = useBaseStore()
const primary = computed(() => store.fields[0])
const title = computed(() => recordTitle(store.ctx, props.record))
const bodyFields = computed(() =>
  props.fields
    .filter((f) => f.uid !== primary.value?.uid)
    .filter((f) => props.showEmpty || f.type === 'formula' || f.type === 'checkbox' || !isEmptyValue(cellValue(props.record, f)))
    .slice(0, props.maxFields),
)
</script>

<template>
  <div class="record-card" @click="$emit('open')">
    <div class="card-title" :class="{ empty: !title }">{{ title || t('record.untitled') }}</div>
    <div v-for="f in bodyFields" :key="f.uid" class="card-field">
      <div class="card-label ellipsis">{{ f.label }}</div>
      <div class="card-value">
        <CellDisplay
          :field="f"
          :record="record"
          :lines="2"
          wrap
          @toggle="store.updateCell(record.uid, f.uid, !record.data[f.uid])"
        />
      </div>
    </div>
    <div v-if="record.commentCount" class="card-footer">
      <AttentionMark v-if="record.attention" :attention="record.attention" class="mark" @click.stop="$emit('open', true)" />
      <span class="comment-count" :title="t('comments.count', { n: record.commentCount })"><MessageSquare :size="12" />{{ record.commentCount }}</span>
    </div>
  </div>
</template>

<style scoped>
.record-card {
  padding: 12px;
  border-radius: 8px;
  background: var(--bg-body);
  border: 1px solid var(--line-border);
  box-shadow: var(--shadow-card);
  cursor: pointer;
  transition:
    box-shadow 0.15s,
    border-color 0.15s;
}
.record-card:hover {
  border-color: var(--line-border-strong);
  box-shadow: 0 4px 12px rgba(var(--shadow-rgb), 0.08);
}
.card-title {
  font-weight: 600;
  line-height: 22px;
  word-break: break-all;
}
.card-title.empty {
  color: var(--text-placeholder);
  font-weight: normal;
}
.card-field {
  margin-top: 8px;
}
.card-label {
  font-size: 12px;
  color: var(--text-placeholder);
  line-height: 18px;
}
.card-value {
  min-height: 22px;
  font-size: 13px;
}
.card-value :deep(.cell-display.numeric) {
  justify-content: flex-start;
}
.card-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  margin-top: 8px;
}
.mark {
  margin-right: auto;
}
.comment-count {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  color: var(--text-placeholder);
}
</style>
