<script setup lang="ts">
import { CircleDot, GitPullRequest, Link, MessageCircle, Table2 } from '@lucide/vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import ProviderIcon from '@/components/common/ProviderIcon.vue'
import { useReference } from '@/composables/useReference'
import type { LinkValue } from '@/types/bitable'
import { linkKind, linkLabel } from '@/utils/links'
import SelectTag from './SelectTag.vue'

/** Shows a link with the icon of its kind, it opens aside unless plain. */
const props = withDefaults(
  defineProps<{
    link: LinkValue
    /** Only shows the link, e.g. in the grid where clicking selects the cell. */
    plain?: boolean
    /** Maximum number of text lines. */
    lines?: number
  }>(),
  { lines: 1 },
)

const { t } = useI18n()
/** The record of another base, of which only the title and the stage are shown. */
const reference = useReference(() => props.link.url)
const ICONS = { github_pr: GitPullRequest, github_issue: CircleDot, chat: MessageCircle, web: Link }
const kind = computed(() => linkKind(props.link.url))
const target = computed(() => (props.plain ? {} : { href: props.link.url, target: '_blank', rel: 'noopener noreferrer' }))
</script>

<template>
  <component :is="plain ? 'span' : 'a'" class="link-tag" v-bind="target" :title="reference ? t('cell.referenceHint') : link.url" @click="!plain && $event.stopPropagation()">
    <Table2 v-if="reference" :size="14" class="link-icon" />
    <ProviderIcon v-else-if="kind === 'github'" icon="github" :size="14" class="link-icon" />
    <component :is="ICONS[kind]" v-else :size="14" class="link-icon" />
    <span class="link-label" :style="{ WebkitLineClamp: lines }">{{ link.title || reference?.title || linkLabel(link) }}</span>
    <SelectTag v-if="reference?.stage" class="link-stage" :name="reference.stage.name" :color="reference.stage.color" />
  </component>
</template>

<style scoped>
.link-tag {
  display: inline-flex;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  color: var(--color-primary);
  text-decoration: none;
}
a.link-tag:hover .link-label {
  text-decoration: underline;
}
.link-icon {
  flex: none;
  margin-top: 4px;
}
.link-stage {
  height: 20px;
  margin-top: 1px;
  padding: 0 8px;
  font-size: 12px;
  line-height: 20px;
}
.link-label {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  word-break: break-all;
  line-height: 22px;
}
</style>
