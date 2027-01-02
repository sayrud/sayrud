<script setup lang="ts">
import { useI18n } from 'vue-i18n'

/** Title of a linked record. */
defineProps<{
  /** Empty if the record is not loaded. */
  title: string
  closable?: boolean
  /** Opens the record when clicked. */
  clickable?: boolean
}>()
const emit = defineEmits<{ close: []; open: [] }>()
const { t } = useI18n()
</script>

<template>
  <a-tag class="record-tag" :class="{ missing: !title, clickable }" :closable="closable" :title="clickable ? t('relation.open') : title" @close="emit('close')" @click="clickable && ($event.stopPropagation(), emit('open'))">
    {{ title || t('relation.missing') }}
  </a-tag>
</template>

<style scoped>
.record-tag.arco-tag {
  flex: none;
  max-width: 100%;
  height: 22px;
  padding: 0 8px;
  border: 1px solid var(--line-border);
  border-radius: 4px;
  font-size: 13px;
  font-weight: 400;
  color: var(--color-text-1);
  background: var(--bg-base);
}
.record-tag :deep(.arco-tag-close-btn) {
  margin-left: 4px;
  color: var(--color-text-3);
}
.record-tag.clickable {
  cursor: pointer;
}
.record-tag.clickable:hover {
  border-color: var(--color-primary);
  color: var(--color-primary);
}
.record-tag.missing.arco-tag {
  color: var(--color-text-3);
}
</style>
