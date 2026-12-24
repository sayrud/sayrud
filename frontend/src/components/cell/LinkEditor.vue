<script setup lang="ts">
import { ExternalLink } from '@lucide/vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { CellValue, LinkValue } from '@/types/bitable'
import { completeAddress, linkOf, MAX_LINK_TITLE_LENGTH, newLink, parseLink } from '@/utils/links'

/** Edits a link, which is saved when the focus leaves the inputs or by Enter. */
const props = defineProps<{
  value: CellValue
  placeholder?: string
  readonly?: boolean
  /** Focuses the address at once, e.g. in the panel of a grid cell. */
  autofocus?: boolean
  /** Replaces the address when editing starts by typing a character. */
  initial?: string
}>()
const emit = defineEmits<{
  change: [value: CellValue]
  /** Whether the inputs hold an address which is not saved. */
  invalid: [value: boolean]
  close: []
}>()
const { t } = useI18n()

const current = computed(() => linkOf(props.value))
const address = ref('')
const title = ref('')
const invalid = ref(false)
watch(invalid, (value) => emit('invalid', value), { flush: 'sync' })
const root = ref<HTMLElement>()
const addressInput = ref<{ focus: () => void }>()

watch(
  current,
  (link) => {
    address.value = link?.url ?? ''
    title.value = link?.title ?? ''
    invalid.value = false
  },
  { immediate: true },
)
if (props.initial !== undefined) address.value = props.initial

onMounted(() => {
  if (props.autofocus) addressInput.value?.focus()
})

/** The address may be typed without a scheme or pasted as a Markdown link, whose title is used unless there is one. */
function draft(): LinkValue | null {
  const link = parseLink(address.value) ?? newLink(completeAddress(address.value))
  return link && newLink(link.url, title.value.trim() || link.title)
}

/** Saves the changes, and returns whether the inputs are valid. */
function save(): boolean {
  if (props.readonly) return true
  const link = draft()
  invalid.value = !link && !!(address.value.trim() || title.value.trim())
  if (invalid.value) return false
  if (JSON.stringify(link) !== JSON.stringify(current.value)) emit('change', link)
  return true
}

function onFocusOut(e: FocusEvent) {
  if (!root.value?.contains(e.relatedTarget as Node | null)) save()
}

function onEnter() {
  if (save()) emit('close')
}

defineExpose({ save })
</script>

<template>
  <div ref="root" class="link-editor" @focusout="onFocusOut">
    <div class="inputs">
      <a-input
        ref="addressInput"
        v-model="address"
        class="address"
        :placeholder="placeholder ?? t('cell.linkPlaceholder')"
        :aria-label="t('cell.linkAddress')"
        :disabled="readonly"
        :error="invalid"
        @press-enter="onEnter"
      />
      <a-input
        v-model="title"
        class="title"
        :placeholder="t('cell.linkTitlePlaceholder')"
        :aria-label="t('cell.linkTitle')"
        :disabled="readonly"
        :max-length="MAX_LINK_TITLE_LENGTH"
        @press-enter="onEnter"
      />
      <a v-if="current" class="icon-btn open" :href="current.url" target="_blank" rel="noopener noreferrer" :title="t('cell.openLink')" :aria-label="t('cell.openLink')">
        <ExternalLink :size="15" />
      </a>
    </div>
    <div v-if="invalid" class="invalid">{{ t('cell.invalidLink') }}</div>
  </div>
</template>

<style scoped>
.inputs {
  display: flex;
  align-items: center;
  gap: 8px;
}
.address {
  flex: 3;
  min-width: 0;
}
.title {
  flex: 2;
  min-width: 0;
}
.open {
  flex: none;
}
.invalid {
  margin-top: 4px;
  font-size: 12px;
  color: var(--color-danger);
}
</style>
