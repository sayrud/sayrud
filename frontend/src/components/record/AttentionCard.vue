<script setup lang="ts">
import { CircleHelp } from '@lucide/vue'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { RecordComment } from '@/api/comments'
import MarkdownView from '@/components/common/MarkdownView.vue'
import { askedNames, canAnswer } from '@/utils/attention'
import { userName, workflowName } from '@/utils/directory'

/** A pending question to answer: choosing the option is the answer, unless there may be more to choose or to add. */
const props = defineProps<{ comment: RecordComment; sending?: boolean }>()
const emit = defineEmits<{ answer: [optionIds: string[], text: string] }>()
const { t } = useI18n()

const attention = computed(() => props.comment.attention!)
const answerable = computed(() => canAnswer(props.comment))
const atOnce = computed(() => !attention.value.multiple && !attention.value.allowText)
const chosen = ref<string[]>([])
const text = ref('')
watch(() => props.comment.id, () => {
  chosen.value = []
  text.value = ''
})

const author = computed(() => {
  const { userId, workflowId } = props.comment.author
  return workflowId ? workflowName(workflowId) || t('member.deletedWorkflow') : userName(userId ?? 0) || t('member.unknown')
})
const names = computed(() => askedNames(attention.value.askedUserIds))

function choose(id: string) {
  if (atOnce.value) emit('answer', [id], '')
  else if (!attention.value.multiple) chosen.value = [id]
  else chosen.value = chosen.value.includes(id) ? chosen.value.filter((x) => x !== id) : [...chosen.value, id]
}
</script>

<template>
  <section class="attention" :aria-label="t('attention.asks', { name: author })">
    <div class="head">
      <CircleHelp :size="15" class="icon" />
      <span class="asks ellipsis">{{ t('attention.asks', { name: author }) }}</span>
      <span v-if="attention.deadline" class="note">{{ t('attention.deadline', { time: dayjs(attention.deadline).format('MM/DD HH:mm') }) }}</span>
    </div>
    <MarkdownView class="question" :source="comment.body" :mention-name="userName" compact />
    <div class="options">
      <button
        v-for="o in attention.options"
        :key="o.id"
        class="option"
        :class="{ chosen: chosen.includes(o.id) }"
        :aria-pressed="atOnce ? undefined : chosen.includes(o.id)"
        :disabled="!answerable || sending"
        @click="choose(o.id)"
      >
        <span class="option-title">{{ o.title }}</span>
        <span v-if="o.description" class="option-description">{{ o.description }}</span>
      </button>
    </div>
    <div v-if="!answerable" class="note">{{ names ? t('attention.waitingFor', { names }) : t('attention.pending') }}</div>
    <template v-else-if="!atOnce">
      <a-textarea v-if="attention.allowText" v-model="text" :placeholder="t('attention.text')" :max-length="5000" :auto-size="{ minRows: 1, maxRows: 6 }" :disabled="sending" />
      <div class="foot">
        <span v-if="attention.multiple" class="note">{{ t('attention.multiple') }}</span>
        <a-button type="primary" size="small" :disabled="!chosen.length" :loading="sending" @click="emit('answer', chosen, text.trim())">{{ t('attention.answer') }}</a-button>
      </div>
    </template>
  </section>
</template>

<style scoped>
.attention {
  display: grid;
  /* The rows keep their heights when the card scrolls. */
  grid-auto-rows: max-content;
  gap: 8px;
  padding: 12px;
  border: 1px solid rgb(var(--orange-3));
  border-radius: 8px;
  background: rgb(var(--orange-1));
}
.head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.icon {
  flex: none;
  color: rgb(var(--orange-6));
}
.asks {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--color-text-1);
}
.note {
  font-size: 12px;
  color: var(--color-text-3);
}
.question {
  font-size: 13.5px;
}
.options {
  display: grid;
  gap: 6px;
}
.option {
  display: grid;
  gap: 2px;
  padding: 7px 12px;
  border: 1px solid var(--color-border-3);
  border-radius: 6px;
  background: var(--bg-body);
  color: var(--color-text-1);
  text-align: left;
  cursor: pointer;
}
.option:hover:not(:disabled) {
  border-color: var(--color-primary);
}
.option.chosen {
  border-color: var(--color-primary);
  background: var(--color-primary-lighter);
}
.option:disabled {
  color: var(--color-text-3);
  cursor: not-allowed;
}
.option-title {
  font-size: 13.5px;
  font-weight: 500;
  word-break: break-word;
}
.option-description {
  font-size: 12px;
  color: var(--color-text-3);
}
.foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
}
</style>
