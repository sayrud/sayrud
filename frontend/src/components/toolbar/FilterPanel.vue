<script setup lang="ts">
import { Plus, Trash } from '@lucide/vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useBaseStore } from '@/stores/base'
import type { FilterConjunction, QueryFilter, SLField, SLView } from '@/types/bitable'
import { filterConditions, joinConditions } from '@/utils/engine'
import { defaultFilterFor } from '@/utils/filters'
import FilterCondition from './FilterCondition.vue'

const { t } = useI18n()

const props = defineProps<{ view: SLView }>()
const store = useBaseStore()

const fields = computed(() => store.fields.filter((field) => field.type !== 'formula'))
const filters = computed(() => props.view.config.filter)

function save(filter: QueryFilter[], conjunction?: FilterConjunction) {
  store.updateViewConfig({ filter, ...(conjunction ? { conjunction } : {}) })
}

function add(field?: SLField) {
  const f = field ?? fields.value[0]
  if (f) save([...filters.value, defaultFilterFor(f)])
}

/** Replaces a condition with its alternatives, the filter is removed with its last condition. */
function setConditions(i: number, conditions: QueryFilter[]) {
  save(filters.value.flatMap((x, j) => (j === i ? (joinConditions(conditions) ?? []) : x)))
}

function change(i: number, j: number, condition: QueryFilter) {
  setConditions(i, filterConditions(filters.value[i]!).map((x, k) => (k === j ? condition : x)))
}

function remove(i: number, j: number) {
  setConditions(i, filterConditions(filters.value[i]!).filter((_x, k) => k !== j))
}

/** The alternative is usually about another field, but the same one is the closest guess. */
function addAlternative(i: number) {
  const conditions = filterConditions(filters.value[i]!)
  const last = conditions[conditions.length - 1]!
  setConditions(i, [...conditions, { ...last, value: '' }])
}

defineExpose({ add })
</script>

<template>
  <div class="filter-panel">
    <div class="panel-head">
      <span class="panel-title">{{ t('toolbar.filterTitle') }}</span>
    </div>
    <div v-if="filters.length > 1" class="conjunction">
      {{ t('toolbar.matchPrefix') }}
      <a-select
        :model-value="view.config.conjunction"
        size="small"
        style="width: 80px"
        @change="(v) => save(filters, v as FilterConjunction)"
      >
        <a-option value="and">{{ t('toolbar.matchAll') }}</a-option>
        <a-option value="or">{{ t('toolbar.matchAny') }}</a-option>
      </a-select>
      {{ t('toolbar.matchSuffix') }}
    </div>
    <div v-if="!filters.length" class="empty">{{ t('toolbar.filterEmpty') }}</div>
    <template v-for="(f, i) in filters" :key="i">
      <div v-for="(condition, j) in filterConditions(f)" :key="j" class="filter-row">
        <span v-if="j" class="or">{{ t('toolbar.or') }}</span>
        <FilterCondition :condition="condition" :fields="fields" @change="(next) => change(i, j, next)" />
        <a-tooltip v-if="j === (f.or?.length ?? 0)" :content="t('toolbar.addAlternative')" mini>
          <button class="icon-btn or-btn" @click="addAlternative(i)">{{ t('toolbar.or') }}</button>
        </a-tooltip>
        <button class="icon-btn" @click="remove(i, j)"><Trash :size="14" /></button>
      </div>
    </template>
    <button class="add" :disabled="!fields.length" @click="add()"><Plus :size="14" /> {{ t('toolbar.addFilter') }}</button>
  </div>
</template>

<style scoped>
.filter-panel {
  width: 600px;
  padding: 14px 16px;
}
.panel-head {
  margin-bottom: 10px;
}
.conjunction {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 10px;
  color: var(--text-caption);
}
.empty {
  padding: 8px 0 12px;
  color: var(--text-placeholder);
}
.filter-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.or {
  flex: none;
  width: 24px;
  color: var(--text-caption);
  text-align: center;
}
.or-btn {
  flex: none;
  width: auto;
  min-width: 24px;
  padding: 0 4px;
  font-size: 12px;
}
.add {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 6px;
  border: none;
  background: transparent;
  color: var(--color-primary);
  border-radius: 6px;
  cursor: pointer;
}
.add:hover {
  background: var(--color-primary-lighter);
}
.add:disabled {
  color: var(--text-disabled);
  cursor: not-allowed;
}
</style>
