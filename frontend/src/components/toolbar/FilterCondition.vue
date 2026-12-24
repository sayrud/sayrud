<script setup lang="ts">
import dayjs from 'dayjs'
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'

import { useBaseStore } from '@/stores/base'
import type { FilterOperation, QueryFilter, SLField } from '@/types/bitable'
import UserAvatar from '@/components/common/UserAvatar.vue'
import { directory, ME_FILTER_VALUE, userOf } from '@/utils/directory'
import { isDateField, isUserField } from '@/utils/fieldTypes'
import { defaultFilterFor, FILTER_OPERATIONS, isListOperation, needsValue } from '@/utils/filters'
import { optionsOf } from '@/utils/format'
import { linkedTableOf } from '@/utils/linkedTables'
import FieldSelect from './FieldSelect.vue'

/** A condition on a field, without its alternatives. */
const props = defineProps<{ condition: QueryFilter; fields: SLField[] }>()
const emit = defineEmits<{ change: [condition: QueryFilter] }>()
const { t } = useI18n()
const store = useBaseStore()

const field = computed(() => store.fields.find((f) => f.uid === props.condition.fieldUID))

function patch(p: Partial<QueryFilter>) {
  emit('change', { ...props.condition, ...p })
}

function changeField(uid: string) {
  const f = store.fields.find((x) => x.uid === uid)
  if (f) emit('change', defaultFilterFor(f))
}

function changeOp(op: FilterOperation) {
  const cur = props.condition
  // Convert the selected value when switching between a single value and a list.
  let value = cur.value
  if (isListOperation(op) && !isListOperation(cur.operation)) value = cur.value ? JSON.stringify([cur.value]) : ''
  else if (!isListOperation(op) && isListOperation(cur.operation)) {
    try {
      value = (JSON.parse(cur.value) as string[])[0] ?? ''
    } catch {
      value = ''
    }
  }
  if (field.value?.type === 'checkbox') value = value || 'true'
  patch({ operation: op, value })
}

function listValue(v: string): string[] {
  try {
    const arr = JSON.parse(v)
    return Array.isArray(arr) ? arr : []
  } catch {
    return []
  }
}

/** Users to filter by: the members, then the users of the current values who left. */
function userChoices(value: string) {
  const members = directory.value.members
  const left = listValue(value)
    .filter((v) => v !== ME_FILTER_VALUE && !members.some((u) => String(u.id) === v))
    .flatMap((v) => userOf(Number(v))?.user ?? [])
  return [...members, ...left]
}

/** Texts typed to find the linked records, keyed by the field. */
const recordQueries = reactive<Record<string, string>>({})
const MAX_RECORD_CHOICES = 100

/** Linked records to filter by: the current ones, then the first ones whose titles have the typed text. */
function recordChoices(field: SLField, value: string) {
  const table = linkedTableOf(field)
  if (!table) return []
  const query = (recordQueries[field.uid] ?? '').trim().toLowerCase()
  const titleOf = (uid: string) => table.title(table.byUID.get(uid)!) || t('record.untitled')
  const current = listValue(value).filter((uid) => table.byUID.has(uid))
  const found: string[] = []
  for (const r of table.records) {
    if (found.length >= MAX_RECORD_CHOICES) break
    if (!current.includes(r.uid) && titleOf(r.uid).toLowerCase().includes(query)) found.push(r.uid)
  }
  return [...current, ...found].map((uid) => ({ uid, title: titleOf(uid) }))
}
</script>

<template>
  <div class="col-field">
    <FieldSelect :fields="fields" :model-value="condition.fieldUID" size="small" @update:model-value="changeField" />
  </div>
  <div class="col-op">
    <a-select :model-value="condition.operation" size="small" @change="(v) => changeOp(v as FilterOperation)">
      <a-option v-for="op in FILTER_OPERATIONS[field?.type ?? 'text']" :key="op.value" :value="op.value">
        {{ op.label }}
      </a-option>
    </a-select>
  </div>
  <div class="col-value">
    <template v-if="needsValue(condition.operation) && field">
      <a-input
        v-if="field.type === 'text' || field.type === 'long_text' || field.type === 'url'"
        :model-value="condition.value"
        size="small"
        :placeholder="t('common.inputPlaceholder')"
        allow-clear
        @input="(v: string) => patch({ value: v })"
        @clear="patch({ value: '' })"
      />
      <a-input-number
        v-else-if="field.type === 'number'"
        :model-value="condition.value === '' ? undefined : Number(condition.value)"
        size="small"
        :placeholder="t('common.inputPlaceholder')"
        @change="(v: number | undefined) => patch({ value: v === undefined || v === null ? '' : String(v) })"
      />
      <a-select
        v-else-if="(field.type === 'single_select' || field.type === 'multi_select') && isListOperation(condition.operation)"
        :model-value="listValue(condition.value)"
        size="small"
        multiple
        :max-tag-count="2"
        :placeholder="t('common.selectPlaceholder')"
        @change="(v) => patch({ value: (v as string[]).length ? JSON.stringify(v) : '' })"
      >
        <a-option v-for="o in optionsOf(field)" :key="o.uid" :value="o.uid">{{ o.name }}</a-option>
      </a-select>
      <a-select
        v-else-if="field.type === 'single_select' || field.type === 'multi_select'"
        :model-value="condition.value || undefined"
        size="small"
        :placeholder="t('common.selectPlaceholder')"
        @change="(v) => patch({ value: (v as string) ?? '' })"
      >
        <a-option v-for="o in optionsOf(field)" :key="o.uid" :value="o.uid">{{ o.name }}</a-option>
      </a-select>
      <a-select
        v-else-if="isUserField(field)"
        :model-value="listValue(condition.value)"
        size="small"
        multiple
        allow-search
        :max-tag-count="2"
        :placeholder="t('common.selectPlaceholder')"
        :filter-option="(input: string, option: { label?: string }) => (option.label ?? '').toLowerCase().includes(input.toLowerCase())"
        @popup-visible-change="(v: boolean) => v && store.loadMembers()"
        @change="(v) => patch({ value: (v as string[]).length ? JSON.stringify(v) : '' })"
      >
        <a-option :value="ME_FILTER_VALUE" :label="t('filter.currentUser')">{{ t('filter.currentUser') }}</a-option>
        <a-option v-for="u in userChoices(condition.value)" :key="u.id" :value="String(u.id)" :label="u.userName">
          <span class="user-option">
            <UserAvatar :name="u.userName" :color="u.color" :avatar-url="u.avatarUrl" :bot="!!u.isBot" :size="18" />
            <span>{{ u.userName }}</span>
          </span>
        </a-option>
      </a-select>
      <a-select
        v-else-if="field.type === 'relation'"
        :model-value="listValue(condition.value)"
        size="small"
        multiple
        allow-search
        :max-tag-count="2"
        :placeholder="t('common.selectPlaceholder')"
        :filter-option="false"
        @search="(text: string) => (recordQueries[condition.fieldUID] = text)"
        @change="(v) => patch({ value: (v as string[]).length ? JSON.stringify(v) : '' })"
      >
        <a-option v-for="r in recordChoices(field, condition.value)" :key="r.uid" :value="r.uid" :label="r.title">{{ r.title }}</a-option>
      </a-select>
      <a-date-picker
        v-else-if="isDateField(field)"
        :model-value="condition.value ? new Date(condition.value) : undefined"
        :day-start-of-week="1"
        size="small"
        style="width: 100%"
        @change="(_v: unknown, d?: Date) => patch({ value: d ? dayjs(d).startOf('day').toISOString() : '' })"
      />
      <a-select
        v-else-if="field.type === 'checkbox'"
        :model-value="condition.value || 'true'"
        size="small"
        @change="(v) => patch({ value: v as string })"
      >
        <a-option value="true">{{ t('group.checked') }}</a-option>
        <a-option value="false">{{ t('group.unchecked') }}</a-option>
      </a-select>
    </template>
  </div>
</template>

<style scoped>
.col-field {
  width: 150px;
  flex: none;
}
.col-op {
  width: 140px;
  flex: none;
}
.col-value {
  flex: 1;
  min-width: 0;
}
.user-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
</style>
