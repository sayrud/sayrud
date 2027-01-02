<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import { ChevronRight } from '@lucide/vue'
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { commentsApi, type RecordComment } from '@/api/comments'
import AttentionCard from '@/components/record/AttentionCard.vue'
import CommentComposer from '@/components/record/CommentComposer.vue'
import CommentItem from '@/components/record/CommentItem.vue'
import { useAuthStore } from '@/stores/auth'
import { useBaseStore } from '@/stores/base'
import {
  applyCommentChange,
  commentDrafts,
  commentSubmissions,
  mentionedIds,
  nextCommentSubmission,
  toBody,
  toEditorText,
  trackMentions,
  type CommentChange,
  type CommentDraft,
} from '@/utils/comments'
import { userName, workflowName } from '@/utils/directory'
import { uuid } from '@/utils/id'
import { foldProgress } from '@/utils/reports'

/** The same as collab.MaxCommentLength of the backend. */
const MAX_COMMENT_LENGTH = 10000

const props = defineProps<{ recordUid: string }>()
const { t } = useI18n()
const store = useBaseStore()
const auth = useAuthStore()

const roots = ref<RecordComment[]>([])
/** The runs of folded reports opened. */
const openedRuns = ref(new Set<number>())
const entries = computed(() => foldProgress(roots.value, openedRuns.value))
const nextCursor = ref(0)
const loading = ref(false)
const loadingMore = ref(false)
const sending = ref(false)
const listEl = ref<HTMLElement>()
const composer = ref<InstanceType<typeof CommentComposer>>()

const emptyDraft: CommentDraft = { text: '', mentions: [] }
const draftKey = computed(() => auth.user ? `${auth.user.id}:${store.activeTableUID}:${props.recordUid}` : undefined)
const editing = shallowRef<{ id: number; draft: CommentDraft }>()
// Replace drafts on edit so a response can clear just the version it submitted.
const draft = computed<CommentDraft>({
  get: () => editing.value?.draft ?? (draftKey.value ? commentDrafts.get(draftKey.value) : undefined) ?? emptyDraft,
  set: (next) => {
    if (editing.value) editing.value = { ...editing.value, draft: next }
    else if (draftKey.value) {
      if (next.text || next.replyTo) commentDrafts.set(draftKey.value, next)
      else commentDrafts.delete(draftKey.value)
    }
  },
})
let disposed = false
let loadSeq = 0
type CommentReplay = Pick<CommentChange, 'action' | 'comment'>[]
/** The comment changes of the record received while each page is read, replayed in order on the page as it may be older. */
const replays = new Set<CommentReplay>()

const replayChanges = (list: RecordComment[], replay: CommentReplay) =>
  replay.reduce((next, change) => applyCommentChange(next, change.action, change.comment), list)

const ids = () => [store.project!.uid, store.activeTableUID] as const

function authorName(c: RecordComment) {
  if (c.author.workflowId) return workflowName(c.author.workflowId) || t('member.deletedWorkflow')
  return userName(c.author.userId ?? 0) || t('member.unknown')
}

/** Resolves the authors and the mentioned users unknown to the directory. */
function resolveNames(list: RecordComment[]) {
  const all = list.flatMap((c) => [c, ...(c.replies ?? [])])
  void store.resolveWriters(
    all.flatMap((c) => [c.author.userId ?? 0, ...mentionedIds(c.body)]),
    all.map((c) => c.author.workflowId ?? 0),
  )
}

async function load(recordUID: string) {
  const seq = ++loadSeq
  loading.value = true
  const replay: CommentReplay = []
  replays.add(replay)
  try {
    const page = await commentsApi.list(...ids(), recordUID)
    if (seq !== loadSeq) return
    roots.value = replayChanges([...page.comments].reverse(), replay)
    nextCursor.value = page.nextCursor
    resolveNames(roots.value)
  } catch (e) {
    if (seq === loadSeq) Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    replays.delete(replay)
    if (seq === loadSeq) loading.value = false
  }
}

/** Applies a change of the comments of the record, kept for replaying on the pages being read. */
function applyChange(action: CommentChange['action'], comment: RecordComment) {
  roots.value = applyCommentChange(roots.value, action, comment)
  for (const replay of replays) replay.push({ action, comment })
}

async function loadEarlier() {
  const recordUID = props.recordUid
  const seq = loadSeq
  loadingMore.value = true
  const replay: CommentReplay = []
  replays.add(replay)
  try {
    const page = await commentsApi.list(...ids(), recordUID, nextCursor.value)
    // The list read again meanwhile has its own cursor.
    if (recordUID !== props.recordUid || seq !== loadSeq) return
    const el = listEl.value
    const bottom = el ? el.scrollHeight - el.scrollTop : 0
    const known = new Set(roots.value.map((r) => r.id))
    roots.value = replayChanges([...[...page.comments].reverse().filter((c) => !known.has(c.id)), ...roots.value], replay)
    nextCursor.value = page.nextCursor
    resolveNames(page.comments)
    // Keep the comments in view where they were.
    await nextTick()
    if (el) el.scrollTop = el.scrollHeight - bottom
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    replays.delete(replay)
    loadingMore.value = false
  }
}

watch(
  draftKey,
  (key) => {
    editing.value = undefined
    roots.value = []
    nextCursor.value = 0
    if (listEl.value) listEl.value.scrollTop = 0
    if (key) void load(props.recordUid)
    else {
      loadSeq++
      loading.value = false
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  disposed = true
  loadSeq++
})

// The changes missed while offline are not replayed.
watch(() => store.commentsVersion, () => { if (draftKey.value) void load(props.recordUid) })

const stopListening = store.onCommentChange((change) => {
  // The linked tables are followed as well, whose records may have the same UID.
  if (change.tableUID !== store.activeTableUID || change.recordUID !== props.recordUid) return
  applyChange(change.action, change.comment)
  resolveNames([change.comment])
})
onBeforeUnmount(stopListening)

function toggleRun(run: number) {
  if (!openedRuns.value.delete(run)) openedRuns.value.add(run)
}

const isOwn = (c: RecordComment) => !c.author.workflowId && !!auth.user && c.author.userId === auth.user.id
/** The reports, the questions and the answers have updated the record, so they stay as they are. */
const canEdit = (c: RecordComment) => isOwn(c) && c.kind === 'comment' && !c.answers
const canDelete = (c: RecordComment) => isOwn(c) || store.canManage

function startReply(c: RecordComment) {
  if (editing.value) cancel()
  let next = { ...draft.value, replyTo: c }
  // The reply mentions the author replied to by default.
  const id = c.author.userId ?? 0
  const name = !c.author.workflowId && id !== auth.user?.id ? userName(id) : ''
  if (name && !next.mentions.some((m) => m.id === id)) {
    const edited = trackMentions(next.text, `@${name} ${next.text}`, next.mentions, { id, name, inserted: name }, next.text.length)
    next = { ...edited, replyTo: c }
  }
  draft.value = next
  composer.value?.focus()
}

function startEdit(c: RecordComment) {
  editing.value = { id: c.id, draft: toEditorText(c.body, userName) }
  composer.value?.focus()
}

function cancel() {
  if (editing.value) editing.value = undefined
  else draft.value = { ...draft.value, replyTo: undefined }
}

async function submit() {
  const key = draftKey.value
  if (!key || sending.value) return
  const userID = auth.user?.id
  const recordUID = props.recordUid
  const submitted = draft.value
  const edit = editing.value
  const body = toBody(submitted.text, submitted.mentions)
  const isCurrent = () => !disposed && key === draftKey.value
  sending.value = true
  try {
    if (edit) {
      const updated = await commentsApi.update(...ids(), recordUID, edit.id, body)
      if (!isCurrent()) return
      applyChange('updated', updated)
      if (editing.value === edit) cancel()
      return
    }
    const submission = nextCommentSubmission(commentSubmissions.get(key), body, submitted.replyTo?.id, uuid)
    commentSubmissions.set(key, submission)
    const created = await commentsApi.create(...ids(), recordUID, body, submitted.replyTo?.id, submission.key)
    if (commentSubmissions.get(key) === submission) commentSubmissions.delete(key)
    if (commentDrafts.get(key) === submitted) commentDrafts.delete(key)
    if (!isCurrent()) return
    applyChange('created', created)
    if (!created.rootId) {
      await nextTick()
      if (isCurrent()) listEl.value?.scrollTo({ top: listEl.value.scrollHeight, behavior: 'smooth' })
    }
  } catch (e) {
    if (auth.user?.id === userID) Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    sending.value = false
  }
}

async function remove(c: RecordComment) {
  const recordUID = props.recordUid
  const key = draftKey.value
  try {
    await commentsApi.remove(...ids(), recordUID, c.id)
    if (disposed || key !== draftKey.value) return
    applyChange('deleted', { ...c, body: '', mentions: [], deleted: true })
    if (editing.value?.id === c.id) cancel()
    if (draft.value.replyTo?.id === c.id) draft.value = { ...draft.value, replyTo: undefined }
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  }
}

// ---- The pending question, shown above the comments ----

const pending = computed(() => store.recordMap.get(props.recordUid)?.attention?.commentId)
/** The question read by its ID, as it may be older than the comments loaded. */
const fetched = shallowRef<RecordComment>()
const question = computed(() => [...roots.value, ...(fetched.value ? [fetched.value] : [])].find((c) => c.id === pending.value))
watch([pending, loading], async ([id]) => {
  if (!id || loading.value || question.value) return
  try {
    const comment = await commentsApi.get(...ids(), props.recordUid, id)
    if (id !== pending.value) return
    fetched.value = comment
    resolveNames([comment])
  } catch {
    // Closed meanwhile, or read again with the next change.
  }
}, { immediate: true })

const answering = ref(false)
/** The answer sent without a confirmed result, sending the same one again is a retry. */
let sent: { answer: string; key: string } | undefined
async function answer(optionIds: string[], text: string) {
  const recordUID = props.recordUid
  const attentionId = question.value?.id
  if (!attentionId || answering.value) return
  const answers = { attentionId, optionIds, ...(text && { text }) }
  if (sent?.answer !== JSON.stringify(answers)) sent = { answer: JSON.stringify(answers), key: uuid() }
  answering.value = true
  try {
    const reply = await commentsApi.answer(...ids(), recordUID, answers, sent.key)
    if (!disposed && recordUID === props.recordUid) applyChange('created', reply)
  } catch (e) {
    Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    answering.value = false
  }
}

/** Name of the comment replied to by a reply, empty when it replies to the root. */
function replyToName(root: RecordComment, reply: RecordComment) {
  if (!reply.replyToId || reply.replyToId === root.id) return ''
  const target = root.replies?.find((r) => r.id === reply.replyToId)
  return target ? authorName(target) : ''
}
</script>

<template>
  <div class="comment-panel">
    <AttentionCard v-if="question" class="question" :comment="question" :sending="answering" @answer="answer" />
    <div ref="listEl" class="comment-list">
      <div v-if="loading && !roots.length" class="state"><a-spin /></div>
      <template v-else>
        <div v-if="nextCursor" class="earlier">
          <a-button type="text" size="mini" :loading="loadingMore" @click="loadEarlier">{{ t('comments.loadEarlier') }}</a-button>
        </div>
        <div v-if="!roots.length" class="state"><a-empty :description="t('comments.empty')" /></div>
        <template v-for="entry in entries" :key="'run' in entry ? `run-${entry.run}` : entry.comment.id">
          <button v-if="'run' in entry" class="run" :aria-expanded="entry.open" @click="toggleRun(entry.run)">
            <ChevronRight :size="14" class="run-icon" :class="{ open: entry.open }" /> {{ t('report.earlier', { n: entry.count }, entry.count) }}
          </button>
          <div v-else class="thread">
            <CommentItem
              :comment="entry.comment"
              :can-reply="true"
              :can-edit="canEdit(entry.comment)"
              :can-delete="canDelete(entry.comment)"
              @reply="startReply(entry.comment)"
              @edit="startEdit(entry.comment)"
              @delete="remove(entry.comment)"
            />
            <div v-if="entry.comment.replies?.length" class="replies">
              <CommentItem
                v-for="reply in entry.comment.replies"
                :key="reply.id"
                :comment="reply"
                reply
                :reply-to-name="replyToName(entry.comment, reply)"
                :can-reply="true"
                :can-edit="canEdit(reply)"
                :can-delete="canDelete(reply)"
                @reply="startReply(reply)"
                @edit="startEdit(reply)"
                @delete="remove(reply)"
              />
            </div>
          </div>
        </template>
      </template>
    </div>
    <CommentComposer
      ref="composer"
      :text="draft.text"
      :mentions="draft.mentions"
      :reply-to-name="draft.replyTo ? authorName(draft.replyTo) : ''"
      :editing="!!editing"
      :sending="sending"
      :max-length="MAX_COMMENT_LENGTH"
      @update:text="draft = { ...draft, text: $event }"
      @update:mentions="draft = { ...draft, mentions: $event }"
      @submit="submit"
      @cancel="cancel"
    />
  </div>
</template>

<style scoped>
.comment-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.question {
  flex: none;
  max-height: 70%;
  margin: 12px 12px 4px 16px;
  overflow: auto;
}
.comment-list {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 8px 12px 12px 16px;
}
.state {
  display: flex;
  justify-content: center;
  padding: 48px 0;
}
.earlier {
  display: flex;
  justify-content: center;
  padding: 4px 0 8px;
}
.thread + .thread {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--color-border-1);
}
.run {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: 34px;
  padding: 4px 6px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-3);
  font-size: 12px;
  cursor: pointer;
}
.run:hover {
  background: var(--color-fill-2);
}
.run-icon {
  transition: transform 0.15s;
}
.run-icon.open {
  transform: rotate(90deg);
}
.replies {
  margin-left: 38px;
  padding-left: 10px;
  border-left: 2px solid var(--color-border-2);
}
</style>
