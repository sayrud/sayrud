<script setup lang="ts">
import { CircleDot, GitPullRequest, Link, MessageCircle } from '@lucide/vue'
import { computed } from 'vue'

import ProviderIcon from '@/components/common/ProviderIcon.vue'
import type { LinkValue } from '@/types/bitable'
import { linkKind, linkLabel } from '@/utils/links'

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

const ICONS = { github_pr: GitPullRequest, github_issue: CircleDot, chat: MessageCircle, web: Link }
const kind = computed(() => linkKind(props.link.url))
const target = computed(() => (props.plain ? {} : { href: props.link.url, target: '_blank', rel: 'noopener noreferrer' }))
</script>

<template>
  <component :is="plain ? 'span' : 'a'" class="link-tag" v-bind="target" :title="link.url" @click="!plain && $event.stopPropagation()">
    <ProviderIcon v-if="kind === 'github'" icon="github" :size="14" class="link-icon" />
    <component :is="ICONS[kind]" v-else :size="14" class="link-icon" />
    <span class="link-label" :style="{ WebkitLineClamp: lines }">{{ linkLabel(link) }}</span>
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
.link-label {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  word-break: break-all;
  line-height: 22px;
}
</style>
