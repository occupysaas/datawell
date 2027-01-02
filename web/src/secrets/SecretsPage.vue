<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { api, type Schemas } from '../api/client'
import AppButton from '../ui/AppButton.vue'
import AppPager from '../ui/AppPager.vue'
import EmptyState from '../ui/EmptyState.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import NewScope from './NewScope.vue'
import ScopeDialog from './ScopeDialog.vue'
import { levelNames } from './names'

// The scopes that this person may use. Their values never come to the browser.
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const found = ref<Schemas['SecretScopes']>()
const failed = ref(false)
const making = ref(false)
const start = ref(0)
const size = 100
const page = computed(() => found.value?.scopes.slice(start.value, start.value + size) ?? [])

async function load() {
  failed.value = false
  try {
    const { data } = await api.GET('/datawell/1/secrets')
    if (!data) throw Error()
    found.value = data
    if (start.value >= data.scopes.length) start.value = 0
  } catch {
    failed.value = true
  }
}
onMounted(load)
function made(name: string) {
  making.value = false
  void load()
  void router.push(`/secrets/${encodeURIComponent(name)}`)
}
</script>

<template>
  <PageHeader :title="t('secrets.title')">
    <AppButton v-if="found?.mayAdd" @click="making = true">{{ t('secrets.newScope') }}</AppButton>
  </PageHeader>
  <p class="mb-4 max-w-prose text-muted">{{ t('secrets.about') }}</p>
  <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!found" />
  <EmptyState v-else-if="!found.scopes.length" :title="t('secrets.empty')" />
  <template v-else>
    <ul>
      <li v-for="scope in page" :key="scope.name" class="border-t border-hair py-3 wrap-anywhere">
        <RouterLink :to="`/secrets/${encodeURIComponent(scope.name)}`" class="font-bold hover:underline"><bdi>{{ scope.name }}</bdi></RouterLink>
        <p class="text-sm text-muted">{{ t('secrets.count', { count: scope.secrets }) }} · {{ t(levelNames[scope.level]) }}</p>
      </li>
    </ul>
    <AppPager v-model:start="start" :total="found.scopes.length" :size="size" />
  </template>
  <NewScope v-if="making" @close="making = false" @made="made" />
  <ScopeDialog v-if="route.params.scope" :key="String(route.params.scope)" :name="String(route.params.scope)" @changed="load" />
</template>
