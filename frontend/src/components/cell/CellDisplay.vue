<script setup lang="ts">
import { Check, ChevronDown, ExternalLink, File, Plus } from '@lucide/vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useBaseStore } from '@/stores/base'
import type { SelectOption, SLField, SLRecord } from '@/types/bitable'
import { cellValue, findOption } from '@/utils/format'
import { attachmentsOf, isAttachmentImage } from '@/utils/attachments'
import { isWriter, memberIds, userName } from '@/utils/directory'
import { linkedRecords, linkedTableOf } from '@/utils/linkedTables'
import { linkOf } from '@/utils/links'
import { markdownText } from '@/utils/markdownText'
import { isLockedField } from '@/utils/writers'
import LinkTag from './LinkTag.vue'
import MemberTag from './MemberTag.vue'
import RecordTag from './RecordTag.vue'
import SelectTag from './SelectTag.vue'

const props = withDefaults(
  defineProps<{
    field: SLField
    record: SLRecord
    /** Maximum number of text lines. */
    lines?: number
    /** Allows the tags to wrap when shown in cards. */
    wrap?: boolean
    /** Shows the controls of the grid cells, which open the attachments and the link instead of clicking the value. */
    controls?: boolean
  }>(),
  { lines: 1, wrap: false, controls: false },
)

const emit = defineEmits<{ toggle: []; open: [] }>()
const { t } = useI18n()

const store = useBaseStore()

const editable = computed(() => store.canEdit && !isLockedField(props.field))
function toggle() {
  if (editable.value) emit('toggle')
}
const value = computed(() => cellValue(props.record, props.field))
const members = computed(() => (props.field.type === 'member' ? memberIds(value.value) : []))
const writer = computed(() => (isWriter(value.value) ? value.value : null))

const options = computed<SelectOption[]>(() => {
  const v = value.value
  if (props.field.type === 'single_select') {
    const o = typeof v === 'string' ? findOption(props.field, v) : undefined
    return o ? [o] : []
  }
  if (props.field.type === 'multi_select' && Array.isArray(v)) {
    return v.flatMap((uid) => typeof uid === 'string' ? findOption(props.field, uid) ?? [] : [])
  }
  return []
})

const formula = computed(() => (props.field.type === 'formula' ? store.ctx.formula(props.record, props.field) : null))
const link = computed(() => (props.field.type === 'url' ? linkOf(value.value) : null))
const relation = computed(() => (props.field.type === 'relation' ? linkedRecords(props.field, value.value) : []))
const text = computed(() => {
  // The long texts are shown without the markup, the detail of the record renders them.
  if (props.field.type === 'long_text') return typeof value.value === 'string' ? markdownText(value.value, userName) : ''
  return store.ctx.text(props.record, props.field)
})
const attachments = computed(() => attachmentsOf(value.value))
const isNumeric = computed(
  () =>
    props.field.type === 'number' ||
    (props.field.type === 'formula' && typeof formula.value?.value === 'number' && !formula.value.error),
)
</script>

<template>
  <div class="cell-display" :class="[`type-${field.type}`, { numeric: isNumeric, wrap }]">
    <template v-if="field.type === 'checkbox'">
      <span class="checkbox" :class="{ checked: !!value, readonly: !editable }" @click.stop="toggle">
        <Check v-if="value" :size="12" :stroke-width="3" />
      </span>
    </template>
    <template v-else-if="field.type === 'single_select' || field.type === 'multi_select'">
      <div class="tags" :class="{ wrap: wrap || lines > 1 }">
        <SelectTag v-for="o in options" :key="o.uid" :name="o.name" :color="o.color" />
      </div>
    </template>
    <template v-else-if="field.type === 'member'">
      <div class="tags members" :class="{ wrap: wrap || lines > 1 }">
        <MemberTag v-for="id in members" :key="id" :user-id="id" />
      </div>
    </template>
    <template v-else-if="field.type === 'created_by' || field.type === 'updated_by'">
      <div class="tags members">
        <MemberTag v-if="writer" :user-id="writer.userId" :workflow-id="writer.workflowId" />
      </div>
    </template>
    <template v-else-if="field.type === 'relation'">
      <!-- The linked table is still loading, or not in the share. -->
      <span v-if="relation.length && !linkedTableOf(field)" class="text pending">{{ t('relation.count', { n: relation.length }, relation.length) }}</span>
      <div v-else class="tags" :class="{ wrap: wrap || lines > 1 }">
        <RecordTag v-for="r in relation" :key="r.uid" :title="r.title" />
      </div>
    </template>
    <template v-else-if="field.type === 'url'">
      <LinkTag v-if="link" :link="link" :plain="controls" :lines="lines" />
      <a
        v-if="link && controls"
        class="link-open cell-control"
        :href="link.url"
        target="_blank"
        rel="noopener noreferrer"
        :title="t('cell.openLink')"
        :aria-label="t('cell.openLink')"
        @click.stop
        @dblclick.stop
      >
        <ExternalLink :size="13" />
      </a>
    </template>
    <template v-else-if="field.type === 'attachment'">
      <div class="attachment-thumbnails" :class="{ wrap }">
        <a-button
          v-if="controls && editable"
          type="text"
          size="small"
          class="attachment-add cell-control"
          :title="t('cell.addLocalFiles')"
          :aria-label="t('cell.addLocalFiles')"
          @mousedown.prevent
          @click.stop="emit('open')"
        >
          <template #icon><Plus :size="16" /></template>
        </a-button>
        <a-button
          v-for="file in attachments"
          :key="file.uid"
          type="secondary"
          size="small"
          class="attachment-thumb"
          :class="{ 'cell-control': controls }"
          :href="controls ? undefined : file.url"
          :title="file.name"
          :aria-label="file.name"
          :target="controls ? undefined : '_blank'"
          :rel="controls ? undefined : 'noopener noreferrer'"
          @mousedown="controls && $event.preventDefault()"
          @click.stop="controls && emit('open')"
        >
          <a-image v-if="isAttachmentImage(file)" :src="file.url" :alt="file.name" width="100%" height="100%" fit="cover" :preview="false" :show-loader="false" loading="lazy" />
          <File v-else :size="18" />
        </a-button>
      </div>
      <a-button
        v-if="controls && (attachments.length || editable)"
        type="text"
        size="mini"
        class="attachment-arrow cell-control"
        :title="field.label"
        :aria-label="field.label"
        @mousedown.prevent
        @click.stop="emit('open')"
      >
        <template #icon><ChevronDown :size="14" /></template>
      </a-button>
    </template>
    <template v-else-if="field.type === 'formula'">
      <span v-if="formula?.error" class="formula-error" :title="formula.error">{{ formula.error }}</span>
      <span v-else class="text" :style="{ WebkitLineClamp: lines }">{{ text }}</span>
    </template>
    <template v-else>
      <span class="text" :style="{ WebkitLineClamp: lines }">{{ text }}</span>
    </template>
  </div>
</template>

<style scoped>
.cell-display {
  display: flex;
  align-items: center;
  min-width: 0;
  width: 100%;
  height: 100%;
}
.cell-display.numeric {
  justify-content: flex-end;
  font-variant-numeric: tabular-nums;
}
.attachment-thumbnails { display: flex; align-items: center; gap: 6px; min-width: 0; overflow: hidden; height: 100%; }
.attachment-thumbnails.wrap { flex-wrap: wrap; }
.attachment-thumb, .attachment-add { display: flex; align-items: center; justify-content: center; flex: none; width: 28px; height: 28px; padding: 0; border: 1px solid var(--line-border); border-radius: 4px; overflow: hidden; background: var(--fill-hover); color: var(--text-caption); cursor: pointer; }
.attachment-thumb :deep(.arco-image) { display: block; border-radius: 0; }
.attachment-thumb :deep(.arco-image-img) { display: block; }
.attachment-add { border-color: transparent; }
.attachment-arrow.arco-btn { margin-left: auto; flex: none; width: 22px; height: 22px; padding: 0; border-radius: 4px; color: var(--text-caption); }
/* Covers the end of a long address while the cell is hovered or selected. */
.link-open {
  position: absolute;
  top: 50%;
  right: 4px;
  display: none;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 4px;
  background: var(--bg-body);
  box-shadow: 0 0 0 1px var(--line-border);
  color: var(--text-caption);
  transform: translateY(-50%);
}
.link-open:hover {
  color: var(--color-primary);
}
.text {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-all;
  white-space: pre-wrap;
  line-height: 22px;
}
.tags {
  display: flex;
  gap: 6px;
  min-width: 0;
  overflow: hidden;
}
.tags.wrap {
  flex-wrap: wrap;
}
.text.pending {
  color: var(--text-placeholder);
}
/* The member names have no background, so they sit closer than the option tags. */
.tags.members {
  gap: 2px;
}
.checkbox {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border: 1.5px solid var(--control-border);
  border-radius: 4px;
  background: var(--bg-body);
  color: #fff;
  cursor: pointer;
  transition: all 0.15s;
}
.checkbox:hover {
  border-color: var(--color-primary);
}
.checkbox.readonly {
  cursor: default;
}
.checkbox.readonly:not(.checked):hover {
  border-color: var(--control-border);
}
.checkbox.checked {
  background: var(--color-primary);
  border-color: var(--color-primary);
}
.formula-error {
  color: var(--color-danger);
  font-size: 12px;
}
</style>
