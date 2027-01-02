<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import UserAvatar from '@/components/common/UserAvatar.vue'
import { useWorkflowEditorStore } from '@/stores/workflowEditor'
import type { FieldDef } from '@/types/workflow'
import { directory } from '@/utils/directory'
import { findStep } from '@/utils/workflow'

/** Selects a bot of the project, or the one in the agent field of the record. */
const props = defineProps<{ stepId: string; field: FieldDef }>()
const { t } = useI18n()
const store = useWorkflowEditorStore()
const config = computed(() => findStep(store.spec!, props.stepId)!.config)
const bots = computed(() => directory.value.members.filter((u) => u.isBot))
const selected = computed(() => (config.value[props.field.key!] as number | undefined) ?? 0)

function change(id: number) {
  if (id) config.value[props.field.key!] = id
  else delete config.value[props.field.key!]
}
</script>

<template>
  <a-select :model-value="selected" allow-search @change="(v) => change(v as number)">
    <a-option :value="0" :label="t('workflow.agent.botOfRecord')">{{ t('workflow.agent.botOfRecord') }}</a-option>
    <a-option v-for="bot in bots" :key="bot.id" :value="bot.id" :label="bot.userName">
      <a-space :size="6"><UserAvatar :name="bot.userName" :color="bot.color" :avatar-url="bot.avatarUrl" :size="20" bot />{{ bot.userName }}</a-space>
    </a-option>
  </a-select>
</template>
