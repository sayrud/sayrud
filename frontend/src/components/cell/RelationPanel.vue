<script setup lang="ts">
import { Check } from '@lucide/vue'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { CellValue, SLField, SLRecord } from '@/types/bitable'
import { linkedRecords, linkedTableOf, recordUIDs, relationOf } from '@/utils/linkedTables'
import RecordTag from './RecordTag.vue'

/** Picks the linked records by their titles. */
const props = defineProps<{
  field: SLField
  value: CellValue
  initialQuery?: string
}>()
const emit = defineEmits<{ change: [value: CellValue]; close: [] }>()
const { t } = useI18n()

/** Records shown at once, the others are found by typing. */
const MAX_SHOWN = 100

const multiple = computed(() => relationOf(props.field).multiple)
const table = computed(() => linkedTableOf(props.field))
const query = ref(props.initialQuery ?? '')
const active = ref(0)
const input = ref<HTMLInputElement>()
const listEl = ref<HTMLElement>()

const selected = computed(() => recordUIDs(props.value))
const titleOf = (record: SLRecord) => table.value?.title(record) || t('record.untitled')
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  const records = table.value?.records ?? []
  return q ? records.filter((r) => titleOf(r).toLowerCase().includes(q)) : records
})
const shown = computed(() => matches.value.slice(0, MAX_SHOWN))

watch(query, () => (active.value = 0))

function toggle(uid: string) {
  if (multiple.value) {
    const next = selected.value.includes(uid) ? selected.value.filter((x) => x !== uid) : [...selected.value, uid]
    emit('change', next.length ? next : null)
    query.value = ''
  } else {
    emit('change', selected.value[0] === uid ? null : [uid])
    emit('close')
  }
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing) return
  const n = Math.max(1, shown.value.length)
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    active.value = (active.value + 1) % n
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    active.value = (active.value - 1 + n) % n
  } else if (e.key === 'Enter') {
    e.preventDefault()
    const record = shown.value[active.value]
    if (record) toggle(record.uid)
  } else if (e.key === 'Backspace' && !query.value && multiple.value && selected.value.length) {
    const next = selected.value.slice(0, -1)
    emit('change', next.length ? next : null)
  } else if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
  }
  void nextTick(() => listEl.value?.querySelector('.active')?.scrollIntoView({ block: 'nearest' }))
}

onMounted(() => input.value?.focus())
</script>

<template>
  <div class="relation-panel" @keydown.stop>
    <div class="search-box">
      <RecordTag v-for="link in multiple ? linkedRecords(field, value) : []" :key="link.uid" :title="link.title" closable @close="toggle(link.uid)" />
      <input ref="input" v-model="query" :placeholder="t('relation.search')" @keydown="onKey" />
    </div>
    <div ref="listEl" class="list">
      <div v-for="(r, i) in shown" :key="r.uid" class="item" :class="{ active: i === active }" @mouseenter="active = i" @click="toggle(r.uid)">
        <span class="title ellipsis" :class="{ untitled: !table?.title(r) }">{{ titleOf(r) }}</span>
        <Check v-if="selected.includes(r.uid)" :size="16" class="check" />
      </div>
      <div v-if="matches.length > shown.length" class="more">{{ t('relation.more', { n: matches.length - shown.length }) }}</div>
      <a-spin v-if="!table" class="empty" />
      <a-empty v-else-if="!matches.length" class="empty" :description="t('relation.empty')" />
    </div>
  </div>
</template>

<style scoped>
.relation-panel {
  width: 100%;
  min-width: 260px;
}
.search-box {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  max-height: 132px;
  overflow: auto;
  padding: 8px 10px;
  border-bottom: 1px solid var(--line-divider);
}
.search-box input {
  flex: 1;
  min-width: 80px;
  height: 24px;
  border: none;
  outline: none;
  font-size: 14px;
  color: var(--color-text-1);
  background: transparent;
}
.search-box input::placeholder {
  color: var(--color-text-4);
}
.list {
  max-height: 320px;
  overflow: auto;
  padding: 4px;
}
.item {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 34px;
  padding: 0 8px;
  border-radius: 6px;
  cursor: pointer;
}
.item.active {
  background: var(--color-fill-2);
}
.title {
  flex: 1;
  min-width: 0;
  color: var(--color-text-1);
}
.title.untitled {
  color: var(--color-text-3);
}
.check {
  flex: none;
  color: var(--color-primary);
}
.more {
  padding: 8px;
  font-size: 12px;
  color: var(--color-text-3);
}
.empty {
  display: block;
  padding: 12px 0;
  text-align: center;
}
</style>
