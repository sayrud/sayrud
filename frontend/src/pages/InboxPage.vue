<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { AtSign, Check, CheckCheck, CircleCheck, CircleHelp, Hourglass, House, UserRoundPlus } from '@lucide/vue'
import dayjs from 'dayjs'
import relativeTime from 'dayjs/plugin/relativeTime'
import { computed, onBeforeUnmount, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { commentsApi, type RecordComment } from '@/api/comments'
import { inboxApi, type InboxItem, type InboxReason, type NotificationType } from '@/api/inbox'
import MarkdownView from '@/components/common/MarkdownView.vue'
import StateIllustration from '@/components/common/StateIllustration.vue'
import UserMenu from '@/components/common/UserMenu.vue'
import AttentionCard from '@/components/record/AttentionCard.vue'
import { useAuthStore } from '@/stores/auth'
import { useInboxStore } from '@/stores/inbox'
import { useSiteStore } from '@/stores/site'
import { attentionLabel } from '@/utils/attention'
import { addResolved, resetDirectory, userName, writerName } from '@/utils/directory'
import { uuid } from '@/utils/id'
import { reasonText } from '@/utils/inbox'
import { reportLabel } from '@/utils/reports'

dayjs.extend(relativeTime)

/** Records read at a time, and the most which are read again at once. */
const PAGE = 20
const MAX_PAGE = 100

const ICONS: Record<NotificationType, Component> = { asked: CircleHelp, waiting: Hourglass, mentioned: AtSign, assigned: UserRoundPlus, ended: CircleCheck }

const { t } = useI18n()
const router = useRouter()
const auth = useAuthStore()
const inbox = useInboxStore()
const site = useSiteStore()

const tab = ref<'open' | 'done'>('open')
const items = ref<InboxItem[]>([])
const total = ref(0)
const loading = ref(true)
const loadingMore = ref(false)
let seq = 0

resetDirectory(auth.user?.id)

async function read(offset: number, limit: number) {
  const current = ++seq
  try {
    const page = await inboxApi.list({ done: tab.value === 'done', limit, offset })
    if (current !== seq) return
    addResolved(page.users.map((user) => ({ user, left: false })), page.workflows)
    // The records may have moved since the previous page.
    const known = offset ? items.value.filter((item) => !page.items.some((next) => next.recordUID === item.recordUID)) : []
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

async function remove(item: InboxItem) {
  items.value = items.value.filter((x) => x !== item)
  await inbox.done(item).catch(toastError)
}

const readAll = () => inbox.done().catch(toastError)

const isPending = (reason: InboxReason) => tab.value === 'open' && reason.type === 'asked' && reason.comment?.attention?.status === 'pending'
const latest = (item: InboxItem) => dayjs(Math.max(...item.reasons.map((r) => dayjs(r.createdAt).valueOf())))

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

const title = computed(() => t('inbox.title'))
watch([title, () => site.info.siteName], () => (document.title = site.title(title.value)), { immediate: true })
void site.ensureLoaded()
</script>

<template>
  <div class="inbox">
    <header class="topbar">
      <button class="icon-btn" :title="t('console.backHome')" :aria-label="t('console.backHome')" @click="router.push('/')"><House :size="17" /></button>
      <h1>{{ title }}</h1>
      <UserMenu />
    </header>
    <main>
      <div class="bar">
        <a-radio-group v-model="tab" type="button">
          <a-radio value="open">{{ t('inbox.open') }}{{ inbox.count ? ` ${inbox.count}` : '' }}</a-radio>
          <a-radio value="done">{{ t('inbox.done') }}</a-radio>
        </a-radio-group>
        <a-button v-if="tab === 'open'" type="text" size="small" class="btn-muted" :disabled="!inbox.unread.size" @click="readAll">
          <template #icon><CheckCheck :size="15" /></template>
          {{ t('inbox.readAll') }}
        </a-button>
      </div>
      <a-spin :loading="loading" class="spin">
        <article v-for="item in items" :key="item.recordUID" class="item">
          <div class="item-head">
            <div class="item-title">
              <button class="title ellipsis" :title="item.title" @click="inbox.open(item)">{{ item.title }}</button>
              <span class="place ellipsis">{{ item.projectName }} / {{ item.tableName }}</span>
            </div>
            <span class="time" :title="latest(item).format('YYYY/MM/DD HH:mm')">{{ latest(item).fromNow() }}</span>
            <a-tooltip v-if="tab === 'open'" :content="t('inbox.remove')" mini>
              <a-button type="text" size="small" class="btn-muted" :aria-label="t('inbox.remove')" @click="remove(item)">
                <template #icon><Check :size="16" /></template>
              </a-button>
            </a-tooltip>
          </div>
          <template v-for="reason in item.reasons" :key="reason.type">
            <AttentionCard
              v-if="isPending(reason)"
              :comment="reason.comment!"
              :sending="answering === reason.comment!.id"
              @answer="(optionIds, text) => answer(item, reason.comment!, optionIds, text)"
            />
            <div v-else class="reason">
              <div class="reason-head">
                <component :is="ICONS[reason.type]" :size="15" class="reason-icon" :class="reason.type" />
                <span>{{ reasonText(reason.type, writerName(reason.actor)) }}</span>
                <a-tag v-if="label(reason)" size="small" :bordered="false" class="label"><span class="ellipsis">{{ label(reason) }}</span></a-tag>
              </div>
              <MarkdownView v-if="reason.comment?.body" class="excerpt" :source="reason.comment.body" :mention-name="userName" compact />
            </div>
          </template>
        </article>
        <a-empty v-if="!loading && !items.length" class="empty" :description="tab === 'open' ? t('inbox.empty') : t('inbox.emptyDone')">
          <template #image><StateIllustration name="no-files" /></template>
        </a-empty>
        <div v-if="items.length < total" class="more">
          <a-button :loading="loadingMore" @click="more">{{ t('inbox.loadMore') }}</a-button>
        </div>
      </a-spin>
    </main>
  </div>
</template>

<style scoped>
.inbox {
  min-height: 100%;
  background: var(--bg-base);
}
.topbar {
  position: sticky;
  top: 0;
  z-index: 10;
  display: flex;
  align-items: center;
  gap: 10px;
  height: 52px;
  padding: 0 16px 0 12px;
  border-bottom: 1px solid var(--line-border);
  background: var(--bg-body);
}
.topbar h1 {
  flex: 1;
  margin: 0;
  font-size: 16px;
  font-weight: 600;
}
main {
  max-width: 760px;
  margin: 0 auto;
  padding: 20px 16px 48px;
}
.bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}
.spin {
  display: block;
  min-height: 160px;
}
.item {
  display: grid;
  gap: 10px;
  padding: 14px 16px;
  border: 1px solid var(--line-border);
  border-radius: 8px;
  background: var(--bg-body);
}
.item + .item {
  margin-top: 10px;
}
.item-head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.item-title {
  display: grid;
  flex: 1;
  min-width: 0;
  justify-items: start;
}
.title {
  max-width: 100%;
  padding: 0;
  border: none;
  background: none;
  color: var(--text-title);
  font: inherit;
  font-size: 15px;
  font-weight: 600;
  line-height: 22px;
  text-align: left;
  cursor: pointer;
}
.title:hover {
  color: var(--color-primary);
}
.place,
.time {
  max-width: 100%;
  font-size: 12px;
  line-height: 18px;
  color: var(--text-placeholder);
}
.time {
  flex: none;
}
.reason {
  min-width: 0;
}
.reason-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 13px;
  line-height: 22px;
  color: var(--text-body);
}
.reason-icon {
  flex: none;
  color: var(--text-caption);
}
.reason-icon.asked,
.reason-icon.waiting {
  color: rgb(var(--orange-6));
}
.label {
  min-width: 0;
  max-width: 100%;
}
.excerpt {
  max-height: 88px;
  margin: 4px 0 0 21px;
  overflow: hidden;
  font-size: 13.5px;
}
.empty {
  padding: 64px 0;
}
.more {
  padding-top: 16px;
  text-align: center;
}
</style>
