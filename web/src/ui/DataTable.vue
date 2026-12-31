<script setup lang="ts">
// Rows of a table as text. Whatever is in them, nothing of it runs. It scrolls by
// itself, and with the keyboard, so that the page stays as wide as the window.
defineProps<{ label: string; columns: readonly string[]; rows: readonly (readonly (string | null)[])[] }>()
const most = 300
const short = (text: string) => (text.length > most ? `${text.slice(0, most)}…` : text)
</script>

<template>
  <div role="region" :aria-label="label" tabindex="0" class="max-w-full overflow-x-auto rounded border border-hair">
    <table class="w-full text-start text-sm">
      <thead>
        <tr><th v-for="(column, i) in columns" :key="i" scope="col" class="border-b border-rule px-3 py-2 text-start font-bold whitespace-nowrap"><bdi>{{ column }}</bdi></th></tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rows" :key="i" class="border-t border-hair first:border-t-0">
          <td v-for="(value, j) in row" :key="j" class="max-w-80 px-3 py-2 align-top wrap-anywhere">
            <span v-if="value === null" class="text-muted italic">NULL</span>
            <bdi v-else class="whitespace-pre-wrap">{{ short(value) }}</bdi>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
