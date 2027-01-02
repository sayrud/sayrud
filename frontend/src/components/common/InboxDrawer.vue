<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { AtSign, Check, CircleCheck, CircleHelp, Hourglass, Settings, UserRoundPlus, X } from '@lucide/vue'
import { computed, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { commentsApi, type RecordComment } from '@/api/comments'
import { inboxApi, type InboxFilter, type InboxItem, type InboxReason, type NotificationType } from '@/api/inbox'
import MarkdownView from '@/components/common/MarkdownView.vue'
import StateIllustration from '@/components/common/StateIllustration.vue'
import AttentionCard from '@/components/record/AttentionCard.vue'
import { keyOf, useInboxStore } from '@/stores/inbox'
import { attentionLabel } from '@/utils/attention'
import { addNames, userName, writerName } from '@/utils/directory'
import { shortTime } from '@/utils/format'
import { uuid } from '@/utils/id'
import { reasonText } from '@/utils/inbox'
import { reportLabel } from '@/utils/reports'

/** Records read at a time, and the most which are read again at once. */
const PAGE = 20
const MAX_PAGE = 100

const ICONS: Record<NotificationType, Component> = { asked: CircleHelp, waiting: Hourglass, mentioned: AtSign, assigned: UserRoundPlus, ended: CircleCheck }

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const inbox = useInboxStore()

const panel = ref<HTMLElement>()
onMounted(() => {
  panel.value?.focus()
  document.addEventListener('pointerdown', onPointerDown, true)
})
onBeforeUnmount(() => document.removeEventListener('pointerdown', onPointerDown, true))

/** A click elsewhere closes it. The button does so itself, and the record opened from here leaves it open. */
function onPointerDown(e: PointerEvent) {
  if (!inbox.viewing && !(e.target as HTMLElement).closest('.inbox-drawer, .inbox-badge')) inbox.drawer = false
}

function onEscape(e: KeyboardEvent) {
  // The record is closed first, and Esc also ends the composition of an input method.
  if (!inbox.viewing && !(e.target as HTMLElement).closest('textarea')) close()
}

function close() {
  inbox.drawer = false
  document.querySelector<HTMLElement>('.inbox-badge button')?.focus()
}

const tab = ref<InboxFilter>('all')
const items = ref<InboxItem[]>([])
/** The records with their first reason, an unread one if there is any, and the others. */
const entries = computed(() => items.value.map((item) => ({ item, reason: item.reasons[0]!, others: item.reasons.slice(1) })))
const total = ref(0)
const loading = ref(true)
const loadingMore = ref(false)
let seq = 0

async function read(offset: number, limit: number) {
  const current = ++seq
  try {
    const page = await inboxApi.list({ filter: tab.value, limit, offset })
    if (current !== seq) return
    addNames(page.users, page.workflows)
    // The records may have moved since the previous page.
    const known = offset ? items.value.filter((item) => !page.items.some((next) => keyOf(next) === keyOf(item))) : []
    items.value = [...known, ...page.items]
    total.value = page.total
  } catch (e) {
    if (current === seq) toastError(e)
  } finally {
    if (current === seq) loading.value = loadingMore.value = false
  }
}

const toastError = (e: unknown) => Message.error(e instanceof Error ? e.message : String(e))

watch(tab, () => {
  loading.value = true
  items.value = []
  void read(0, PAGE)
}, { immediate: true })
watch(() => inbox.version, () => void read(0, Math.min(Math.max(items.value.length, PAGE), MAX_PAGE)))
onBeforeUnmount(() => seq++)

function more() {
  loadingMore.value = true
  void read(items.value.length, PAGE)
}

const markRead = (item?: InboxItem) => inbox.done(item).catch(toastError)

const empty = computed(() => ({ all: t('inbox.empty'), unread: t('inbox.emptyUnread'), mentioned: t('inbox.emptyMentions') })[tab.value])
const isPending = (reason: InboxReason) => reason.type === 'asked' && reason.comment?.attention?.status === 'pending'

/** The stage of the task, how it ended, or how the question was closed. */
function label({ comment, stageName }: InboxReason) {
  if (comment?.attention) return attentionLabel(comment.attention)
  return comment?.report?.status === 'ended' ? reportLabel(comment.report) : stageName
}

const answering = ref(0)
/** The answer sent without a confirmed result, sending the same one again is a retry. */
let sent: { answer: string; key: string } | undefined
async function answer(item: InboxItem, question: RecordComment, optionIds: string[], text: string) {
  if (answering.value) return
  const answers = { attentionId: question.id, optionIds, ...(text && { text }) }
  if (sent?.answer !== JSON.stringify(answers)) sent = { answer: JSON.stringify(answers), key: uuid() }
  answering.value = question.id
  try {
    await commentsApi.answer(item.projectUID, item.tableUID, item.recordUID, answers, sent.key)
    Message.success(t('attention.answered'))
  } catch (e) {
    toastError(e)
  } finally {
    answering.value = 0
    // Someone else may have answered it.
    void inbox.refresh()
  }
}
</script>

<template>
  <!-- Without the mask of the drawers of Arco, so the click closing it also does what it is for. -->
  <aside ref="panel" class="inbox-drawer" :style="{ top: `${route.meta.inbox}px` }" tabindex="-1" :aria-label="t('inbox.title')" @keydown.esc="onEscape">
    <header class="head">
      <h2>{{ t('inbox.title') }}</h2>
      <button class="icon-btn" :title="t('inbox.settings')" :aria-label="t('inbox.settings')" @click="router.push({ name: 'settings-preferences' })"><Settings :size="17" /></button>
      <button class="icon-btn" :title="t('common.close')" :aria-label="t('common.close')" @click="close"><X :size="18" /></button>
    </header>
    <a-tabs v-model:active-key="tab" hide-content class="tabs">
      <a-tab-pane key="all" :title="t('inbox.all')" />
      <a-tab-pane key="unread" :title="t('inbox.unread')" />
      <a-tab-pane key="mentioned" :title="t('inbox.mentions')" />
      <template #extra>
        <a-tooltip :content="t('inbox.readAllHint')" position="br" mini>
          <a-button type="text" size="small" class="btn-muted" :disabled="!inbox.unread.size" :aria-label="t('inbox.readAll')" @click="markRead()">
            <template #icon><CircleCheck :size="15" /></template>
            <span class="read-all">{{ t('inbox.readAll') }}</span>
          </a-button>
        </a-tooltip>
      </template>
    </a-tabs>
    <div class="list">
      <a-spin :loading="loading" class="spin">
        <article v-for="{ item, reason, others } in entries" :key="keyOf(item)" class="item">
          <span class="type" :class="reason.type"><component :is="ICONS[reason.type]" :size="17" /></span>
          <div class="reason">
            <strong class="ellipsis">{{ reasonText(reason.type, writerName(reason.actor)) }}</strong>
            <span class="time">{{ shortTime(reason.createdAt) }}</span>
            <a-tooltip v-if="reason.unread" :content="t('inbox.read')" mini>
              <button class="dot" :aria-label="t('inbox.read')" @click="markRead(item)"><Check :size="14" /></button>
            </a-tooltip>
          </div>
          <button class="title" @click="inbox.open(item)">{{ item.title }}</button>
          <div class="place">
            <a-tag v-if="label(reason) && !isPending(reason)" size="small" :bordered="false" class="label"><span class="ellipsis" :title="label(reason)">{{ label(reason) }}</span></a-tag>
            <span class="ellipsis" :title="`${item.projectName} / ${item.tableName}`">{{ item.projectName }} / {{ item.tableName }}</span>
          </div>
          <AttentionCard
            v-if="isPending(reason)"
            plain
            :comment="reason.comment!"
            :sending="answering === reason.comment!.id"
            @answer="(optionIds, text) => answer(item, reason.comment!, optionIds, text)"
          />
          <MarkdownView v-else-if="reason.comment?.body" class="excerpt" :source="reason.comment.body" :mention-name="userName" compact />
          <span v-else-if="reason.comment?.deleted" class="text-desc">{{ t('comments.deleted') }}</span>
          <template v-for="other in others" :key="other.type">
            <div class="reason other">
              <component :is="ICONS[other.type]" :size="14" class="other-icon" />
              <span class="ellipsis">{{ reasonText(other.type, writerName(other.actor)) }}</span>
              <a-tag v-if="label(other)" size="small" :bordered="false" class="label"><span class="ellipsis" :title="label(other)">{{ label(other) }}</span></a-tag>
              <span class="time">{{ shortTime(other.createdAt) }}</span>
            </div>
            <MarkdownView v-if="other.unread && other.comment?.body" class="excerpt" :source="other.comment.body" :mention-name="userName" compact />
          </template>
          <a-button class="view" @click="inbox.open(item)">{{ t('inbox.view') }}</a-button>
        </article>
        <a-empty v-if="!loading && !items.length" class="empty" :description="empty">
          <template #image><StateIllustration name="no-files" /></template>
        </a-empty>
        <div v-if="items.length < total" class="more">
          <a-button :loading="loadingMore" @click="more">{{ t('inbox.loadMore') }}</a-button>
        </div>
      </a-spin>
    </div>
  </aside>
</template>

<style scoped>
.inbox-drawer {
  position: fixed;
  right: 0;
  bottom: 0;
  /* Above the page, below the dialogs, the dropdowns and the floating panels. */
  z-index: 900;
  display: flex;
  flex-direction: column;
  width: min(420px, 100vw);
  border-left: 1px solid var(--line-border);
  background: var(--bg-popover);
  box-shadow: 0 0 24px rgba(var(--shadow-rgb), 0.16);
  /* The shadow does not reach over the header. */
  clip-path: inset(0 0 0 -32px);
  outline: none;
}
.inbox-drawer-enter-active,
.inbox-drawer-leave-active {
  transition: transform 0.3s cubic-bezier(0.34, 0.69, 0.1, 1);
}
.inbox-drawer-enter-from,
.inbox-drawer-leave-to {
  transform: translateX(100%);
}
@media (prefers-reduced-motion: reduce) {
  .inbox-drawer-enter-active,
  .inbox-drawer-leave-active { transition: none; }
}
.head {
  display: flex;
  flex: none;
  align-items: center;
  gap: 4px;
  height: 56px;
  padding: 0 16px 0 24px;
}
.head h2 {
  flex: 1;
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--text-title);
}
.tabs {
  flex: none;
}
.tabs :deep(.arco-tabs-tab:first-of-type) {
  margin-left: 24px;
}
/* The tabs of most languages leave no room for it on a phone. */
@media (max-width: 419px) {
  .read-all { display: none; }
}
.list {
  flex: 1;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.spin {
  display: block;
  min-height: 160px;
}
.item {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 6px;
  justify-items: start;
  padding: 16px 20px 18px 68px;
}
.item + .item::before {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  left: 68px;
  border-top: 1px solid var(--line-divider);
}
.type {
  position: absolute;
  top: 16px;
  left: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 1px solid var(--line-border);
  border-radius: 50%;
  color: var(--color-primary);
}
.type.asked,
.type.waiting {
  color: rgb(var(--orange-6));
}
.type.ended {
  color: rgb(var(--green-6));
}
.reason {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 22px;
  color: var(--text-title);
}
.reason.other {
  gap: 6px;
  margin-top: 4px;
  font-size: 13px;
  color: var(--text-body);
}
.other-icon {
  flex: none;
  color: var(--text-caption);
}
.time {
  flex: none;
  margin-left: auto;
  font-size: 12px;
  color: var(--text-placeholder);
}
/* The dot of what is unread turns into the button to read it. */
.dot {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  margin: 0 -6px;
  padding: 0;
  border: none;
  border-radius: 4px;
  background: none;
  color: var(--text-caption);
  cursor: pointer;
}
.dot::before {
  content: '';
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--color-danger);
}
.dot svg {
  display: none;
}
.dot:is(:hover, :focus-visible) {
  background: var(--fill-hover);
}
.dot:is(:hover, :focus-visible)::before {
  display: none;
}
.dot:is(:hover, :focus-visible) svg {
  display: block;
}
.title {
  max-width: 100%;
  padding: 0;
  border: none;
  background: none;
  color: var(--text-body);
  line-height: 22px;
  text-align: left;
  overflow-wrap: anywhere;
  cursor: pointer;
}
.title:hover {
  color: var(--color-primary);
}
.place {
  display: flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  font-size: 12px;
  line-height: 20px;
  color: var(--text-placeholder);
}
.label {
  flex: 0 1 auto;
  min-width: 0;
}
.item > .attention,
.excerpt {
  width: 100%;
}
.excerpt {
  display: -webkit-box;
  overflow: hidden;
  font-size: 13.5px;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
}
.view {
  margin-top: 6px;
  border-color: var(--line-border-strong);
  background: none;
}
.view:hover {
  background: var(--fill-hover);
}
.empty {
  padding: 96px 0;
}
.more {
  padding: 4px 0 20px;
  text-align: center;
}
</style>
