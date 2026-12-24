<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import dayjs from 'dayjs'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { credentialsApi, type CredentialUse } from '@/api/workflow'
import { userName } from '@/utils/directory'

/** The requests which the bots have sent with the credential, the newest first. */
const props = defineProps<{ projectUid: string; credentialUid: string }>()
const { t } = useI18n()

const uses = ref<CredentialUse[]>([])
const cursor = ref(0)
const loading = ref(false)
let request = 0

async function load(more = false) {
  const current = ++request
  loading.value = true
  try {
    const page = await credentialsApi.uses(props.projectUid, props.credentialUid, more ? cursor.value : undefined)
    if (current !== request) return
    uses.value = more ? [...uses.value, ...page.items] : page.items
    cursor.value = page.nextCursor
  } catch (e) {
    if (current === request) Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    if (current === request) loading.value = false
  }
}
watch(() => props.credentialUid, () => {
  uses.value = []
  void load()
}, { immediate: true })

const color = (use: CredentialUse) => (!use.finishedAt ? 'gray' : !use.status || use.status >= 400 ? 'red' : 'green')
const result = (use: CredentialUse) => (!use.finishedAt ? t('credentialPage.usePending') : use.status ? `${use.status} · ${t('workflow.debug.duration', { ms: use.durationMs })}` : use.error)
</script>

<template>
  <section>
    <a-typography-title :heading="6" class="heading">{{ t('credentialPage.uses') }}</a-typography-title>
    <a-typography-text type="secondary" class="description">{{ t('credentialPage.usesDescription') }}</a-typography-text>
    <a-spin :loading="loading" class="list">
      <div v-for="use in uses" :key="use.id" class="use">
        <div class="line">
          <a-tag size="small">{{ use.method }}</a-tag>
          <span class="ellipsis" :title="use.url">{{ use.url }}</span>
        </div>
        <div class="line text-desc">
          <a-tag size="small" :color="color(use)" :title="use.error || undefined" class="result">{{ result(use) }}</a-tag>
          <span class="ellipsis">
            {{ userName(use.userId) }} ·
            <router-link v-if="use.title" :to="{ path: `/base/${projectUid}/${use.tableUID}`, query: { record: use.recordUID } }">{{ use.title }}</router-link>
            <template v-else>{{ t('credentialPage.useDeleted') }}</template>
          </span>
          <span class="time">{{ dayjs(use.createdAt).format('YYYY-MM-DD HH:mm') }}</span>
        </div>
      </div>
      <div v-if="!uses.length && !loading" class="text-desc">{{ t('credentialPage.usesEmpty') }}</div>
      <a-button v-if="cursor" long size="small" @click="load(true)">{{ t('workflow.runs.loadMore') }}</a-button>
    </a-spin>
  </section>
</template>

<style scoped>
.heading {
  margin: 0 0 4px;
}
.description {
  display: block;
  margin-bottom: 12px;
  font-size: 12px;
}
.list {
  display: block;
}
.use {
  display: grid;
  gap: 6px;
  padding: 10px 0;
  border-top: 1px solid var(--line-divider);
}
.line {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.line a {
  color: var(--color-primary);
  text-decoration: none;
}
.line a:hover {
  text-decoration: underline;
}
.result {
  flex: none;
  max-width: 50%;
}
.time {
  flex: none;
  margin-left: auto;
}
</style>
