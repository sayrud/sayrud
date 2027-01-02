<script setup lang="ts">
import { Pencil } from '@lucide/vue'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import MarkdownView from '@/components/common/MarkdownView.vue'
import type { CellValue } from '@/types/bitable'
import { userName } from '@/utils/directory'

/** Shows a Markdown text, which turns into an editor with a preview when clicked, and is saved when the focus leaves it. */
const props = defineProps<{
  value: CellValue
  placeholder?: string
  readonly?: boolean
  /** Keeps editing from the start in the panel of a grid cell, which closes instead. */
  panel?: boolean
  /** Replaces the text when editing starts by typing a character. */
  initial?: string
}>()
const emit = defineEmits<{ change: [value: CellValue]; close: [] }>()
const { t } = useI18n()

const text = computed(() => (typeof props.value === 'string' ? props.value : ''))
const editing = ref(!!props.panel)
const tab = ref<'write' | 'preview'>('write')
const draft = ref(props.initial ?? text.value)
const root = ref<HTMLElement>()
const input = ref<{ $el: HTMLElement }>()

// The changes of the others do not replace the text being edited.
watch(text, (value) => {
  if (!editing.value) draft.value = value
})

const showEditor = computed(() => !props.readonly && (editing.value || !text.value))

function focusInput() {
  const el = input.value?.$el.querySelector('textarea')
  if (!el) return
  el.focus()
  el.setSelectionRange(el.value.length, el.value.length)
}
onMounted(() => {
  if (props.panel) void nextTick(focusInput)
})

function startEditing() {
  if (props.readonly || editing.value) return
  draft.value = text.value
  editing.value = true
  void nextTick(focusInput)
}

function onViewClick(e: MouseEvent) {
  // Following a link and selecting a part of the text are not editing.
  if ((e.target as Element).closest('a') || window.getSelection()?.toString()) return
  startEditing()
}

function save() {
  const next = draft.value.trim() ? draft.value : null
  if (next !== (text.value || null)) emit('change', next)
}

function finish() {
  save()
  if (props.panel) {
    emit('close')
    return
  }
  editing.value = false
  tab.value = 'write'
}

function onFocusOut(e: FocusEvent) {
  if (!editing.value || root.value?.contains(e.relatedTarget as Node | null)) return
  // Switching to another window saves the text but keeps the editor open.
  if (props.panel || !document.hasFocus()) save()
  else finish()
}

function showTab(value: 'write' | 'preview') {
  // The hidden input loses the focus, move it first so it does not leave the editor.
  root.value?.focus()
  tab.value = value
  if (value === 'write') void nextTick(focusInput)
}

defineExpose({ save })
</script>

<template>
  <div
    v-if="showEditor"
    ref="root"
    class="long-text-editor"
    tabindex="-1"
    @focusin="editing = true"
    @focusout="onFocusOut"
    @keydown.esc.stop.prevent="finish"
    @keydown.enter.ctrl.prevent="finish"
    @keydown.enter.meta.prevent="finish"
  >
    <div v-if="editing" class="tabs" @mousedown.prevent>
      <a-radio-group type="button" size="mini" :model-value="tab" @change="(v) => showTab(v as 'write' | 'preview')">
        <a-radio value="write">{{ t('cell.write') }}</a-radio>
        <a-radio value="preview">{{ t('cell.preview') }}</a-radio>
      </a-radio-group>
      <span class="hint">{{ t('cell.markdownHint') }}</span>
    </div>
    <a-textarea
      v-show="tab === 'write'"
      ref="input"
      v-model="draft"
      :placeholder="placeholder ?? t('common.inputPlaceholder')"
      :auto-size="{ minRows: panel ? 8 : 3, maxRows: 18 }"
    />
    <div v-if="tab === 'preview'" class="preview">
      <MarkdownView v-if="draft.trim()" :source="draft" :mention-name="userName" compact />
      <span v-else class="empty">{{ t('cell.nothingToPreview') }}</span>
    </div>
  </div>
  <div v-else class="long-text-view" :class="{ editable: !readonly }" @click="onViewClick">
    <MarkdownView v-if="text" :source="text" :mention-name="userName" compact />
    <span v-else class="empty">{{ placeholder }}</span>
    <button v-if="!readonly" type="button" class="icon-btn sm edit" :title="t('common.edit')" :aria-label="t('common.edit')" @click.stop="startEditing"><Pencil :size="13" /></button>
  </div>
</template>

<style scoped>
.long-text-editor {
  outline: none;
}
.tabs {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 6px;
}
.hint {
  font-size: 12px;
  color: var(--text-placeholder);
}
.preview {
  min-height: 80px;
  max-height: 420px;
  overflow: auto;
  padding: 6px 12px;
  border: 1px solid var(--line-border);
  border-radius: 6px;
}
.long-text-view {
  position: relative;
  min-height: 32px;
  padding: 5px 10px;
  border: 1px solid transparent;
  border-radius: 6px;
  background: var(--bg-base);
}
.long-text-view.editable {
  padding-right: 34px;
  cursor: text;
}
.long-text-view.editable:hover {
  border-color: var(--line-border-strong);
}
.edit {
  position: absolute;
  top: 4px;
  right: 4px;
  opacity: 0;
}
.long-text-view:hover .edit,
.edit:focus-visible {
  opacity: 1;
}
.empty {
  color: var(--text-placeholder);
}
</style>
