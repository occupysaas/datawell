<script setup lang="ts">
import { onMounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible, type CompatibleSchemas } from '../api/client'
import { catchFocus, focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TextInput from '../ui/TextInput.vue'
import ServiceDialog from './ServiceDialog.vue'

// Accounts for programs, such as an import that runs every night.
type Account = CompatibleSchemas['IamServicePrincipal']
const PATH = '/api/2.0/preview/scim/v2/ServicePrincipals'
const { t } = useI18n()
const size = 25
const top = useTemplateRef<HTMLElement>('top')
const start = ref(0)
const page = ref<{ total: number; accounts: Account[] }>()
const failed = ref(false)
const open = ref(false)
const tokens = ref(false)
const chosen = ref<Account>()
const name = ref('')
const nameError = ref(false)
const actionFailed = ref(false)
const busy = ref(false)
let latest = 0

async function load() {
  const mine = ++latest
  failed.value = false
  let data
  try {
    data = (await compatible.GET(PATH, { params: { query: { startIndex: start.value + 1, count: size } } })).data
  } catch {
    // Handled below, like an answer without data.
  }
  if (mine !== latest) return
  failed.value = !data
  if (!data) return
  const accounts = data.Resources ?? []
  // The last account on a page can be gone.
  if (!accounts.length && start.value) return void (start.value = Math.max(0, start.value - size))
  page.value = { total: data.totalResults ?? 0, accounts }
}
onMounted(load)
watch(start, load)

function begin(account?: Account) {
  chosen.value = account
  name.value = ''
  nameError.value = actionFailed.value = false
  open.value = true
}
function show(account: Account) {
  chosen.value = account
  tokens.value = true
}
async function save() {
  if (busy.value) return
  const wanted = name.value.trim()
  nameError.value = !chosen.value && (!wanted || [...wanted].length > 255)
  if (nameError.value) return focusError('#service')
  busy.value = true
  actionFailed.value = false
  try {
    const { response } = chosen.value
      ? await compatible.DELETE(`${PATH}/{id}`, { params: { path: { id: chosen.value.id ?? '' } } })
      : await compatible.POST(PATH, { body: { displayName: wanted } })
    // 404: someone else deleted it, which is just as good.
    if (response.ok || (chosen.value && response.status === 404)) {
      await load()
      open.value = false
      void catchFocus(() => top.value?.querySelector('button'))
    } else actionFailed.value = true
  } catch {
    actionFailed.value = true
  }
  busy.value = false
}
</script>

<template>
  <div ref="top" class="mb-4">
    <p class="mb-4 max-w-prose text-muted">{{ t('services.about') }}</p>
    <AppButton variant="primary" @click="begin()">{{ t('services.add') }}</AppButton>
  </div>
  <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!page" />
  <EmptyState v-else-if="!page.accounts.length" quiet :title="t('services.empty')" />
  <template v-else>
    <ul>
      <li v-for="a in page.accounts" :key="a.id" class="flex flex-wrap items-center gap-2 border-t border-hair py-3 wrap-anywhere">
        <div class="min-w-0 grow basis-64">
          <p :id="`service-${a.id}`" class="font-bold"><bdi>{{ a.displayName }}</bdi></p>
          <p class="text-sm text-muted"><bdi dir="ltr">{{ a.applicationId }}</bdi><template v-if="!a.active"> · {{ t('people.inactive') }}</template></p>
        </div>
        <AppButton :aria-describedby="`service-${a.id}`" @click="show(a)">{{ t('tokens.title') }}</AppButton>
        <AppButton variant="danger" :aria-describedby="`service-${a.id}`" @click="begin(a)">{{ t('action.delete') }}</AppButton>
      </li>
    </ul>
    <AppPager v-model:start="start" :total="page.total" :size="size" />
  </template>
  <ServiceDialog v-if="chosen?.id" :key="chosen.id" v-model:open="tokens" :account="chosen" />
  <AppDialog v-model:open="open" :busy="busy" :title="chosen ? t('services.deleteTitle') : t('services.add')" :dirty="!chosen && name !== ''">
    <form id="service" novalidate @submit.prevent="save">
      <template v-if="chosen">
        <p class="mb-3 wrap-anywhere"><bdi class="font-bold">{{ chosen.displayName }}</bdi></p>
        <p>{{ t('services.deleteText') }}</p>
      </template>
      <FormField v-else :label="t('field.name')" :hint="t('services.nameHint')" :error="nameError ? t('groups.nameWrong') : ''"><TextInput v-model="name" dir="auto" autocomplete="off" /></FormField>
      <p role="alert" class="font-bold text-accent">{{ actionFailed ? t('error.save') : '' }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="service" :variant="chosen ? 'danger' : 'primary'" :busy="busy">{{ chosen ? t('action.delete') : t('services.add') }}</AppButton>
    </template>
  </AppDialog>
</template>
