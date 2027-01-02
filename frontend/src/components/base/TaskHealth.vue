<script setup lang="ts">
import { CircleX, Hourglass, TimerOff, X } from '@lucide/vue'
import type { Component } from 'vue'
import { useI18n } from 'vue-i18n'

import { useBaseStore } from '@/stores/base'
import type { TaskProblemKey } from '@/utils/taskHealth'

/** The numbers of the agent tasks with problems, nothing if all is well. A click shows only those tasks. */
const { t } = useI18n()
const store = useBaseStore()

const LOOK: Record<TaskProblemKey, { icon: Component; label: () => string; hint: () => string }> = {
  stalled: { icon: TimerOff, label: () => t('taskHealth.stalled'), hint: () => t('taskHealth.stalledHint') },
  failed: { icon: CircleX, label: () => t('taskHealth.failed'), hint: () => t('taskHealth.failedHint') },
  waiting: { icon: Hourglass, label: () => t('taskHealth.waiting'), hint: () => t('taskHealth.waitingHint') },
}
const focused = (key: TaskProblemKey) => store.focusedProblem?.key === key
</script>

<template>
  <div v-if="store.taskProblems.length" class="health" role="group" :aria-label="t('taskHealth.title')">
    <a-tooltip v-for="{ key, count } in store.taskProblems" :key="key" :content="focused(key) ? t('taskHealth.showView') : LOOK[key].hint()" position="bottom">
      <button type="button" class="problem" :class="[key, { active: focused(key) }]" :aria-pressed="focused(key)" @click="store.focusProblem(focused(key) ? null : key)">
        <component :is="LOOK[key].icon" :size="14" />
        {{ LOOK[key].label() }}
        <span class="count">{{ count }}</span>
        <X v-if="focused(key)" :size="12" />
      </button>
    </a-tooltip>
  </div>
</template>

<style scoped>
.health {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--line-divider);
}
.problem {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid transparent;
  border-radius: 12px;
  background: transparent;
  color: var(--text-caption);
  font-size: 12px;
  cursor: pointer;
}
.problem:hover {
  background: var(--fill-hover);
}
.problem.stalled svg:first-child,
.problem.waiting svg:first-child {
  color: rgb(var(--orange-6));
}
.problem.failed svg:first-child {
  color: var(--color-danger);
}
.count {
  color: var(--text-title);
  font-weight: 600;
}
.problem.active {
  border-color: var(--color-primary);
  background: var(--color-primary-lighter);
  color: var(--text-title);
}
</style>
