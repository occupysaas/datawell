<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible, type CompatibleSchemas } from '../api/client'
import { levelNames } from '../sql/levels'
import AppButton from '../ui/AppButton.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'

// Who may do what with a job. Changing it has a dialog of its own.
const props = defineProps<{ id: number }>()
const { t } = useI18n()
const list = ref<CompatibleSchemas['IamAccessControlResponse'][]>()
const failed = ref(false)
async function load() {
  failed.value = false
  try {
    const { data } = await compatible.GET('/api/2.0/permissions/{request_object_type}/{request_object_id}', {
      params: { path: { request_object_type: 'jobs', request_object_id: String(props.id) } },
    })
    if (!data) throw Error()
    list.value = data.access_control_list ?? []
  } catch {
    failed.value = true
  }
}
onMounted(load)
</script>

<template>
  <p v-if="failed" role="alert">{{ t('error.title') }} <AppButton @click="load">{{ t('error.retry') }}</AppButton></p>
  <LoadingSpinner v-else-if="!list" />
  <ul v-else class="my-4">
    <li v-for="(who, i) in list" :key="i" class="border-t border-hair py-2 wrap-anywhere">
      <bdi class="font-bold">{{ who.group_name || who.display_name || who.user_name || who.service_principal_name }}</bdi>
      <template v-for="p in who.all_permissions" :key="p.permission_level"> · {{ levelNames[p.permission_level!] ? t(levelNames[p.permission_level!]!) : p.permission_level }}</template>
    </li>
  </ul>
</template>
