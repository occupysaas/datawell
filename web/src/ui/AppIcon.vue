<script setup lang="ts">
// Original line icons on a 24 by 24 grid. Decorative: the control or text
// beside an icon carries its name.
const paths = {
  globe: 'M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18M3 12h18M12 3c-5 5-5 13 0 18M12 3c5 5 5 13 0 18',
  theme: 'M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18M12 3v18M12 7l5 0M12 12h9M12 17h5',
  menu: 'M4 6h16M4 12h16M4 18h16',
  close: 'M5 5l14 14M19 5L5 19',
  account: 'M12 4a4 4 0 1 0 0 8a4 4 0 1 0 0-8M4 21c0-4 3-6 8-6s8 2 8 6',
  back: 'M20 12H4M10 6l-6 6 6 6',
  check: 'M4 13l5 5L20 6',
  trash: 'M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13',
  more: 'M12 5v.01M12 12v.01M12 19v.01',
  file: 'M5 3h9l5 5v13H5zM14 3v6h5M9 13h6M9 17h4',
  folder: 'M3 6h6l2 3h10v10H3z',
  notebook: 'M6 3h13v18H6zM10 3v18M3 8h3M3 12h3M3 16h3',
  table: 'M3 5h18v14H3zM3 10h18M9 10v9M15 10v9',
  arrow: 'M4 12h16M14 6l6 6-6 6',
}
export type IconName = keyof typeof paths
// These point along the line of text, so they turn around in Hebrew.
const mirrored = new Set<IconName>(['arrow', 'back'])
defineProps<{ name: IconName }>()
</script>

<template>
  <svg :class="{ 'rtl:-scale-x-100': mirrored.has(name) }" viewBox="0 0 24 24" class="size-5 shrink-0" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <path :d="paths[name]" />
  </svg>
</template>
