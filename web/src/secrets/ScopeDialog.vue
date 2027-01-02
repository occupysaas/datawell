<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { api, compatible, type Schemas } from '../api/client'
import { useDates } from '../app/dates'
import { useSessionStore } from '../stores/session'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import { code, levelNames } from './names'
import SecretForm from './SecretForm.vue'
import ShareScope from './ShareScope.vue'

// One scope: the names of its secrets, and who may use them.
const props = defineProps<{ name: string }>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const { formatTime } = useDates()
const router = useRouter()
const session = useSessionStore()
const scope = ref<Schemas['SecretScopeDetails']>()
const problem = ref('')
const notice = ref('')
const failed = ref('')
const busy = ref(false)
const start = ref(0)
const size = 100
const canCopy = !!navigator.clipboard // only on HTTPS and on this computer
const copied = ref('')
const uncopied = ref(false)
const writes = computed(() => scope.value?.level !== 'READ')
const manages = computed(() => scope.value?.level === 'MANAGE')
const tabs = computed(() => [{ key: 'secrets', label: t('secrets.title') }, ...(manages.value ? [{ key: 'access', label: t('catalog.access') }] : [])])
const page = computed(() => scope.value?.secrets.slice(start.value, start.value + size) ?? [])
const accessStart = ref(0)
const accessPage = computed(() => scope.value?.access?.slice(accessStart.value, accessStart.value + size) ?? [])

/** An empty name adds a secret. */
const editing = ref<string>()
const sharing = ref(false)
/** What the question is about: a secret, somebody's access, or the whole scope. */
const asking = ref<{ secret?: string; access?: Schemas['SecretAccess'] }>()
const question = computed(() => asking.value?.secret ? 'secrets.deleteTitle' : asking.value?.access ? 'share.remove' : 'secrets.deleteScope')

let latest = 0
async function load() {
  const mine = ++latest
  problem.value = ''
  try {
    const { data, response } = await api.GET('/datawell/1/secrets/scope', { params: { query: { name: props.name } } })
    if (mine !== latest) return
    scope.value = data
    if (!data) problem.value = response.status === 404 ? 'secrets.missing' : 'error.title'
    else {
      if (start.value >= data.secrets.length) start.value = 0
      if (accessStart.value >= (data.access?.length ?? 0)) accessStart.value = 0
    }
  } catch {
    if (mine !== latest) return
    scope.value = undefined
    problem.value = 'error.title'
  }
}
onMounted(load)
/** The dialog that made the change stays busy until the page shows it. */
async function saved(what: string) {
  notice.value = what
  await load()
  editing.value = asking.value = undefined
  sharing.value = false
  emit('changed')
}
let copies = 0
async function copy(key: string) {
  const mine = ++copies
  copied.value = ''
  uncopied.value = false
  await nextTick() // so that a second copy is read out too
  try {
    await navigator.clipboard.writeText(code(scope.value!.name, key))
    if (mine === copies) copied.value = key
  } catch {
    if (mine === copies) uncopied.value = true // not allowed
  }
}
function ask(what: typeof asking.value) {
  failed.value = ''
  asking.value = what
}
async function remove() {
  if (busy.value || !asking.value || !scope.value) return
  const { secret: key, access } = asking.value
  const body = { scope: scope.value.name }
  busy.value = true
  failed.value = ''
  try {
    const { response } = key ? await compatible.POST('/api/2.0/secrets/delete', { body: { ...body, key } })
      : access ? await api.PUT('/datawell/1/secrets/access', { body: { ...body, principal: access.principal, group: access.group, level: 'NONE' } })
        : await compatible.POST('/api/2.0/secrets/scopes/delete', { body })
    // 404: somebody else was faster, which is just as good. But for access, it is about
    // the scope, and nothing was taken away.
    if (!response.ok && (access || response.status !== 404)) failed.value = response.status === 409 ? 'secrets.lockout' : response.status === 403 || response.status === 404 ? 'notebooks.refused' : 'error.save'
    else if (key || access) await saved(key ? 'secrets.deleted' : 'secrets.unshared')
    else {
      asking.value = undefined
      emit('changed')
      void close()
    }
  } catch {
    failed.value = 'error.save'
  } finally {
    busy.value = false
  }
}
const close = () => router.push('/secrets')
/** Nobody locks themself out by accident. */
const own = (who: Schemas['SecretAccess']) => !who.group && who.principal.toLowerCase() === session.user?.emailAddress?.toLowerCase()
</script>

<template>
  <AppDialog :open="true" large :title="scope?.name ?? name" :tabs="scope ? tabs : undefined" @update:open="close">
    <div v-if="problem" role="alert">
      <p class="mb-4">{{ t(problem) }}</p>
      <AppButton @click="load">{{ t('error.retry') }}</AppButton>
    </div>
    <LoadingSpinner v-else-if="!scope" />
    <template v-else>
      <p role="status" class="font-bold">{{ notice ? t(notice) : '' }}</p>
      <TabPanel tab="secrets">
        <p v-if="!scope.ready" class="mb-4 font-bold text-accent">{{ t('secrets.noKey') }}</p>
        <div v-if="writes" class="mb-4 flex flex-wrap gap-2">
          <AppButton :disabled="!scope.ready" @click="editing = ''">{{ t('secrets.add') }}</AppButton>
          <AppButton v-if="manages" variant="danger" @click="ask({})">{{ t('secrets.deleteScope') }}</AppButton>
        </div>
        <p v-if="!scope.secrets.length">{{ t('secrets.none') }}</p>
        <ul>
          <li v-for="(one, i) in page" :key="one.key" class="flex flex-wrap items-center gap-2 border-t border-hair py-3 wrap-anywhere">
            <div class="min-w-0 grow">
              <p :id="`secret-${i}`" class="font-bold"><bdi>{{ one.key }}</bdi></p>
              <p class="text-sm text-muted">{{ t('secrets.changed', { date: formatTime(one.updated) }) }}</p>
              <code dir="ltr" class="text-sm">{{ code(scope.name, one.key) }}</code>
            </div>
            <AppButton v-if="canCopy" :aria-describedby="`secret-${i}`" @click="copy(one.key)">{{ t(copied === one.key ? 'tokens.copied' : 'secrets.copy') }}</AppButton>
            <template v-if="writes">
              <AppButton :disabled="!scope.ready" :aria-describedby="`secret-${i}`" @click="editing = one.key">{{ t('secrets.replace') }}</AppButton>
              <AppButton variant="danger" :aria-describedby="`secret-${i}`" @click="ask({ secret: one.key })">{{ t('action.delete') }}</AppButton>
            </template>
          </li>
        </ul>
        <AppPager v-model:start="start" :total="scope.secrets.length" :size="size" />
        <p role="status" class="sr-only">{{ copied ? t('tokens.copied') : '' }}</p>
        <p role="alert" class="font-bold text-accent">{{ uncopied ? t('secrets.uncopied') : '' }}</p>
      </TabPanel>
      <TabPanel v-if="manages" tab="access">
        <p class="mb-4 max-w-prose">{{ t('secrets.exposed') }}</p>
        <AppButton class="mb-4" @click="sharing = true">{{ t('share.title') }}</AppButton>
        <ul>
          <li v-for="(who, i) in accessPage" :key="`${who.group} ${who.principal}`" class="flex flex-wrap items-center gap-2 border-t border-hair py-2 wrap-anywhere">
            <p class="min-w-0 grow"><span :id="`access-${i}`"><bdi class="font-bold">{{ who.everyone ? t('share.everyone') : who.name }}</bdi><template v-if="!who.everyone && who.principal !== who.name"> · <bdi>{{ who.principal }}</bdi></template></span><br><span class="text-sm text-muted">{{ t(levelNames[who.level]) }}</span></p>
            <AppButton v-if="!own(who)" :aria-describedby="`access-${i}`" @click="ask({ access: who })">{{ t('share.remove') }}</AppButton>
          </li>
        </ul>
        <AppPager v-model:start="accessStart" :total="scope.access?.length ?? 0" :size="size" />
      </TabPanel>
      <SecretForm v-if="editing !== undefined" :scope="scope.name" :secret="editing || undefined" :done="() => saved('secrets.saved')" @close="editing = undefined" />
      <ShareScope v-if="sharing" :scope="scope.name" :done="() => saved('secrets.shared')" @close="sharing = false" />
      <AppDialog v-if="asking" :open="true" :busy="busy" :title="t(question)" @update:open="asking = undefined">
        <p class="mb-3 font-bold wrap-anywhere"><bdi>{{ asking.secret ?? (asking.access ? asking.access.everyone ? t('share.everyone') : asking.access.name : scope.name) }}</bdi></p>
        <p v-if="!asking.access">{{ t(asking.secret ? 'secrets.deleteText' : 'secrets.deleteScopeText') }}</p>
        <p v-else>{{ t('secrets.known') }}</p>
        <p role="alert" class="font-bold text-accent">{{ failed ? t(failed) : '' }}</p>
        <template #footer="{ close: stop }">
          <AppButton @click="stop">{{ t('action.cancel') }}</AppButton>
          <AppButton variant="danger" :busy="busy" @click="remove">{{ t(asking.access ? 'share.remove' : 'action.delete') }}</AppButton>
        </template>
      </AppDialog>
    </template>
  </AppDialog>
</template>
