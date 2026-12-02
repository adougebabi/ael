<script setup lang="ts">
import { computed } from "vue";
import { markdown } from "../text";
const props = defineProps<{ src: string }>();
const html = computed(() => markdown(props.src));
</script>
<template><article class="markdown" v-html="html"></article></template>
