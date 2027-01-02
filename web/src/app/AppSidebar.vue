<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { sections } from '../router'
import { useSessionStore } from '../stores/session'

const { t } = useI18n()
const session = useSessionStore()
const route = useRoute()
// Also on pages below a section, which have routes of their own.
const shown = computed(() => sections.filter((section) => !('secrets' in section) || session.secrets))
const here = (path: string) => route.path === path || route.path.startsWith(path + '/')
const link = 'flex min-h-11 items-center border-s-4 border-transparent ps-3 pe-4 font-bold hover:bg-tag focus-visible:-outline-offset-3'
</script>

<template>
  <RouterLink v-for="section in shown" :key="section.path" :to="section.path" :class="[link, { 'border-rule! bg-tag': here(section.path) }]">{{ t(section.title) }}</RouterLink>
  <RouterLink v-if="session.administrator" to="/administration" class="mt-4" :class="link">{{ t('admin.title') }}</RouterLink>
</template>
