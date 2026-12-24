<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { Plus, Trash } from '@lucide/vue'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { ACTION_ICONS } from '@/components/record/actionIcons'
import type { FieldAction, SelectOption } from '@/types/bitable'
import { newActionUID } from '@/utils/id'
import { cleanActions, MAX_FIELD_ACTIONS } from '@/utils/recordActions'

/** Edits the actions of a single select field which the people can not change themselves. */
const props = defineProps<{ actions: FieldAction[]; options: SelectOption[] }>()
const emit = defineEmits<{ 'update:actions': [actions: FieldAction[]] }>()
const visible = defineModel<boolean>('visible', { required: true })
const { t } = useI18n()

const draft = ref<Required<FieldAction>[]>([])
const edited = (a: Partial<FieldAction>): Required<FieldAction> => ({ uid: a.uid ?? newActionUID(), name: a.name ?? '', icon: a.icon ?? 'zap', confirm: a.confirm ?? '', options: [...(a.options ?? [])] })
watch(visible, (open) => {
  if (open) draft.value = props.actions.length ? props.actions.map(edited) : [edited({})]
})

function confirm() {
  // An action left empty is one not needed.
  const kept = draft.value.filter((a) => a.name.trim() || a.confirm.trim() || a.options.length)
  if (kept.some((a) => !a.name.trim())) {
    Message.warning(t('recordAction.nameRequired'))
    return false
  }
  emit('update:actions', cleanActions(kept))
  return true
}
</script>

<template>
  <a-modal v-model:visible="visible" :title="t('recordAction.edit')" :width="640" :on-before-ok="confirm" unmount-on-close>
    <div class="hint">{{ t('recordAction.hint') }}</div>
    <div v-for="(action, i) in draft" :key="action.uid" class="action">
      <a-select v-model="action.icon" class="icon" :aria-label="t('recordAction.icon')">
        <template #label="{ data }"><component :is="ACTION_ICONS[data?.value] ?? ACTION_ICONS.zap" :size="16" class="icon-label" /></template>
        <a-option v-for="(icon, name) in ACTION_ICONS" :key="name" :value="name"><component :is="icon" :size="16" class="icon-label" /></a-option>
      </a-select>
      <div class="settings">
        <a-input v-model="action.name" :max-length="50" :placeholder="t('recordAction.name')" :input-attrs="{ 'aria-label': t('recordAction.name') }" />
        <label class="setting">
          <span>{{ t('recordAction.options') }}</span>
          <a-select v-model="action.options" multiple allow-clear :max-tag-count="4" :placeholder="t('recordAction.optionsAll')">
            <a-option v-for="o in options" :key="o.uid" :value="o.uid" :label="o.name">{{ o.name }}</a-option>
          </a-select>
        </label>
        <label class="setting">
          <span>{{ t('recordAction.confirm') }}</span>
          <a-input v-model="action.confirm" :max-length="200" :placeholder="t('recordAction.confirmPlaceholder')" />
        </label>
      </div>
      <a-button type="text" size="small" class="btn-muted" :aria-label="t('common.delete')" @click="draft.splice(i, 1)">
        <template #icon><Trash :size="15" /></template>
      </a-button>
    </div>
    <a-button v-if="draft.length < MAX_FIELD_ACTIONS" type="text" size="small" @click="draft.push(edited({}))">
      <template #icon><Plus :size="15" /></template>
      {{ t('recordAction.add') }}
    </a-button>
  </a-modal>
</template>

<style scoped>
.hint {
  margin-bottom: 12px;
  font-size: 13px;
  color: var(--text-caption);
}
.action {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 12px 0;
  border-top: 1px solid var(--line-border);
}
.action :deep(.icon) {
  flex: none;
  width: 64px;
}
.icon-label {
  display: block;
  margin: 7px 0;
}
.settings {
  display: grid;
  flex: 1;
  gap: 8px;
  min-width: 0;
}
.setting {
  display: grid;
  grid-template-columns: 96px minmax(0, 1fr);
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--text-caption);
}
</style>
