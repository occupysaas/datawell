<script setup lang="ts">
import { inject } from 'vue'
import { controlClass, fieldKey } from './field'

const model = defineModel<string>({ default: '' })
const field = inject(fieldKey)
// `secret` shows dots, as a password field does, which can't have several lines.
defineProps<{ secret?: boolean }>()
</script>

<template>
  <textarea
    :id="field?.id"
    v-model="model"
    rows="5"
    :dir="secret ? 'ltr' : 'auto'"
    :autocomplete="secret ? 'off' : undefined"
    :autocapitalize="secret ? 'off' : undefined"
    :spellcheck="secret ? false : undefined"
    :aria-describedby="field?.describedBy.value"
    :aria-invalid="field?.invalid.value || undefined"
    :class="[controlClass, field?.invalid.value ? 'border-accent' : 'border-rule', { '[-webkit-text-security:disc]': secret }]"
    class="h-auto min-h-32 resize-y py-2"
  />
</template>
