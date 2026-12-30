<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import EmptyState from '../ui/EmptyState.vue'
import PageHeader from '../ui/PageHeader.vue'

// Stands in for a section until its roadmap item brings the real page.
defineProps<{ title: string }>()
const { t } = useI18n()
</script>

<template>
  <PageHeader :title="t(title)" />
  <EmptyState quiet :title="t('home.title')" :text="t('home.text')" />
</template>
