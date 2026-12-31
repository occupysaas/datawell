<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Schemas } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import CheckBox from '../ui/CheckBox.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import TextArea from '../ui/TextArea.vue'
import TextInput from '../ui/TextInput.vue'

// Where Python packages come from, and which ones people may install.
const { t } = useI18n()
const path = '/datawell/1/library-settings'
const saved = ref<Schemas['LibrarySettings']>()
const open = ref(false)
const tab = ref('')
const failed = ref(false)
const busy = ref(false)
const done = ref(false)
const error = ref('')
/** The field that the server or this page refused. */
const wrong = ref('')
const empty = { url: '', hosts: '', keep: true, username: '', password: '', age: '', onlyApproved: false, approved: '', refuseMarked: false, accepted: '' }
const form = ref({ ...empty })
const before = ref('')
/** What the form began with. Somebody else's change makes it another one. */
let revision = ''
const dirty = computed(() => JSON.stringify(form.value) !== before.value)
const lines = (text: string) => text.split(/[\s,;]+/).filter(Boolean)
const plainUrl = (url: string) => url.trim().replace(/\/+$/, '')
/** Whether the saved password still belongs to the address in the form. */
const kept = computed(() => !!saved.value?.signIn && plainUrl(form.value.url) === saved.value.url)
// What was typed for one address never goes to another.
watch(() => plainUrl(form.value.url), () => { form.value.username = form.value.password = '' })
const tabs = computed(() => [
  { key: 'source', label: t('libraries.source'), error: ['url', 'hosts', 'signIn', 'minAgeDays'].includes(wrong.value) },
  { key: 'rules', label: t('libraries.rules'), error: ['approved', 'accepted'].includes(wrong.value) },
])

async function load() {
  failed.value = false
  try {
    saved.value = (await api.GET(path)).data
    failed.value = !saved.value
  } catch {
    failed.value = true
  }
}
onMounted(load)

function start() {
  const now = saved.value
  if (busy.value || !now) return
  form.value = {
    ...empty, url: now.url, hosts: now.hosts.join('\n'), age: String(now.minAgeDays),
    onlyApproved: now.onlyApproved, approved: now.approved.join('\n'), refuseMarked: now.refuseMarked, accepted: now.accepted.join('\n'),
  }
  revision = now.revision
  before.value = JSON.stringify(form.value)
  wrong.value = error.value = ''
  done.value = false
  open.value = true
}

function refuse(field: string) {
  wrong.value = field
  void focusError('#library-settings')
}
async function save() {
  if (busy.value) return
  wrong.value = error.value = ''
  const f = form.value
  const own = f.url.trim() !== ''
  const keep = kept.value && f.keep
  if (!own && !/^\d{1,3}$/.test(f.age.trim())) return refuse('minAgeDays')
  if (own && !keep && !f.username !== !f.password) return refuse('signIn')
  busy.value = true
  try {
    const { response, error: refusal } = await api.PUT(path, { body: {
      revision,
      url: f.url.trim(),
      hosts: own ? lines(f.hosts) : [],
      minAgeDays: own ? saved.value?.minAgeDays ?? 7 : Number(f.age),
      onlyApproved: f.onlyApproved,
      approved: lines(f.approved),
      refuseMarked: f.refuseMarked,
      accepted: lines(f.accepted),
      keepSignIn: keep,
      ...(own && !keep && f.username ? { username: f.username, password: f.password } : {}),
    } })
    if (response.ok) {
      await load()
      open.value = false
      done.value = true
    } else if (response.status === 400) {
      const [field] = Object.keys(((refusal ?? {}) as { errors?: Record<string, string> }).errors ?? {})
      if (field) refuse(field)
      else error.value = 'error.save'
    } else error.value = response.status === 409 ? 'libraries.stale' : 'error.save'
    // Closing the form then shows what is saved now.
    if (response.status === 409) await load()
  } catch {
    error.value = 'error.save'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!saved" />
  <div v-else class="max-w-xl wrap-anywhere">
    <p class="mb-4 text-muted">{{ t('libraries.about') }}</p>
    <div v-if="!saved.ready" class="mb-4">
      <p class="font-bold">{{ t('libraries.off') }}</p>
      <p>{{ t('libraries.offText') }}</p>
    </div>
    <div class="mb-4 flex flex-wrap items-center gap-4">
      <AppButton @click="start">{{ t('action.editSettings') }}</AppButton>
      <p role="status">{{ done ? t('libraries.saved') : '' }}</p>
    </div>
    <h2 class="mb-3 text-lg">{{ t('libraries.source') }}</h2>
    <dl class="mb-6 grid gap-3">
      <div><dt class="font-bold">{{ t('libraries.from') }}</dt><dd><bdi v-if="saved.url" dir="ltr">{{ saved.url }}</bdi><template v-else>{{ t('libraries.pypi') }}</template></dd></div>
      <template v-if="saved.url">
        <div v-if="saved.hosts.length"><dt class="font-bold">{{ t('libraries.hosts') }}</dt><dd v-for="host in saved.hosts" :key="host"><bdi dir="ltr">{{ host }}</bdi></dd></div>
        <div><dt class="font-bold">{{ t('libraries.signIn') }}</dt><dd>{{ t(saved.signIn ? 'state.on' : 'state.off') }}</dd></div>
      </template>
      <div v-else><dt class="font-bold">{{ t('libraries.age') }}</dt><dd>{{ saved.minAgeDays }}</dd></div>
    </dl>
    <h2 class="mb-3 text-lg">{{ t('libraries.rules') }}</h2>
    <dl class="grid gap-3">
      <div><dt class="font-bold">{{ t('libraries.onlyApproved') }}</dt><dd>{{ t(saved.onlyApproved ? 'state.on' : 'state.off') }}</dd></div>
      <div v-if="saved.onlyApproved || saved.approved.length"><dt class="font-bold">{{ t('libraries.approved') }}</dt><dd><bdi v-if="saved.approved.length" dir="ltr">{{ saved.approved.join(', ') }}</bdi><template v-else>{{ t('state.none') }}</template></dd></div>
      <div><dt class="font-bold">{{ t('libraries.refuseMarked') }}</dt><dd>{{ t(saved.refuseMarked ? 'state.on' : 'state.off') }}</dd></div>
      <div v-if="saved.accepted.length"><dt class="font-bold">{{ t('libraries.accepted') }}</dt><dd><bdi dir="ltr">{{ saved.accepted.join(', ') }}</bdi></dd></div>
    </dl>
    <AppDialog v-model:open="open" v-model:tab="tab" wide :title="t('libraries.settings')" :tabs="tabs" :dirty="dirty" :busy="busy">
      <form v-if="open" id="library-settings" class="wrap-anywhere" novalidate @submit.prevent="save">
        <TabPanel tab="source">
          <FormField :label="t('libraries.url')" :hint="t('libraries.urlHint')" :error="wrong === 'url' ? t('libraries.urlWrong') : ''">
            <TextInput v-model="form.url" dir="ltr" autocomplete="off" />
          </FormField>
          <template v-if="form.url.trim()">
            <FormField :label="t('libraries.hosts')" :hint="t('libraries.hostsHint')" :error="wrong === 'hosts' ? t('libraries.hostsWrong') : ''">
              <TextArea v-model="form.hosts" />
            </FormField>
            <p class="mb-4">{{ t('libraries.serverToo') }}</p>
            <CheckBox v-if="kept" v-model="form.keep" :label="t('libraries.signInKeep')" />
            <template v-if="saved.keepsPasswords && !(kept && form.keep)">
              <FormField :label="t('libraries.username')" :hint="t('libraries.signInHint')" :error="wrong === 'signIn' ? t('libraries.signInWrong') : ''">
                <TextInput v-model="form.username" dir="auto" autocomplete="off" />
              </FormField>
              <FormField :label="t('signIn.password')">
                <TextInput v-model="form.password" type="password" autocomplete="new-password" />
              </FormField>
            </template>
            <p v-else-if="!saved.keepsPasswords">{{ t('libraries.noKey') }}</p>
          </template>
          <FormField v-else :label="t('libraries.age')" :hint="t('libraries.ageHint')" :error="wrong === 'minAgeDays' ? t('libraries.ageWrong') : ''">
            <TextInput v-model="form.age" inputmode="numeric" autocomplete="off" />
          </FormField>
        </TabPanel>
        <TabPanel tab="rules">
          <p class="mb-4">{{ t('libraries.next') }}</p>
          <CheckBox v-model="form.onlyApproved" :label="t('libraries.onlyApproved')" :hint="t('libraries.onlyApprovedHint')" />
          <FormField v-if="form.onlyApproved || form.approved" :label="t('libraries.approved')" :hint="t('libraries.namesHint')" :error="wrong === 'approved' ? t('libraries.namesWrong') : ''">
            <TextArea v-model="form.approved" />
          </FormField>
          <CheckBox v-model="form.refuseMarked" :label="t('libraries.refuseMarked')" :hint="t('libraries.refuseMarkedHint')" />
          <FormField v-if="form.refuseMarked || form.accepted" :label="t('libraries.accepted')" :hint="t('libraries.namesHint')" :error="wrong === 'accepted' ? t('libraries.namesWrong') : ''">
            <TextArea v-model="form.accepted" />
          </FormField>
        </TabPanel>
        <p role="alert" class="mt-3 font-bold text-accent">{{ error && t(error) }}</p>
      </form>
      <template #footer="{ close }">
        <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
        <AppButton type="submit" form="library-settings" variant="primary" :busy="busy">{{ t('action.save') }}</AppButton>
      </template>
    </AppDialog>
  </div>
</template>
