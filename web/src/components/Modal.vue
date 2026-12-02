<script setup lang="ts">
import { onMounted, onUnmounted } from "vue";
import AppIcon from "./AppIcon.vue";
defineProps<{ title: string }>();
const emit = defineEmits<{ close: [] }>();
const key = (e: KeyboardEvent) => { if (e.key === "Escape") emit("close"); };
onMounted(() => window.addEventListener("keydown", key));
onUnmounted(() => window.removeEventListener("keydown", key));
</script>
<template>
  <div class="overlay" @mousedown.self="emit('close')">
    <section class="dialog" role="dialog" aria-modal="true" :aria-label="title">
      <div class="row" style="margin-bottom:18px"><h2 class="grow">{{ title }}</h2><button class="icon-button" aria-label="关闭" @click="emit('close')"><AppIcon name="x" /></button></div>
      <slot />
      <footer v-if="$slots.footer"><slot name="footer" /></footer>
    </section>
  </div>
</template>
