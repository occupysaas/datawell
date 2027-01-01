<script setup lang="ts">
import { onMounted, ref, useTemplateRef } from 'vue'
import { pictureBytes } from './picture'

// A picture that someone's code made. It is painted here, so it needs no address and
// the Content-Security-Policy stays strict.
const props = defineProps<{ type: string; data: string; label: string; broken: string }>()
const canvas = useTemplateRef<HTMLCanvasElement>('canvas')
const failed = ref(false)
onMounted(async () => {
  try {
    const bytes = pictureBytes(props.data, props.type)
    if (!bytes) return void (failed.value = true)
    const picture = await createImageBitmap(new Blob([bytes], { type: props.type }))
    if (canvas.value) {
      canvas.value.width = picture.width
      canvas.value.height = picture.height
      canvas.value.getContext('2d')?.drawImage(picture, 0, 0)
    }
    picture.close()
  } catch {
    failed.value = true
  }
})
</script>

<template>
  <p v-if="failed" class="text-sm text-muted">{{ broken }}</p>
  <!-- Charts are mostly drawn for a white page. -->
  <canvas v-else ref="canvas" role="img" :aria-label="label" class="h-auto max-w-full justify-self-start rounded bg-white" />
</template>
