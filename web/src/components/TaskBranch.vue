<script setup lang="ts">
import { ref } from "vue";
import { api, explain, p } from "../api";
import type { Task } from "../types";
import TaskRow from "./TaskRow.vue";

// One task row and, when unfolded, its subtasks, which can unfold in turn.
const props = defineProps<{ task: Task; depth: number; showParent?: boolean; foldable?: boolean }>();
const emit = defineEmits<{ error: [string] }>();
const kids = ref<Task[] | null>(null);
const unfolded = ref(false);
async function toggle() {
  unfolded.value = !unfolded.value;
  if (!unfolded.value || kids.value) return;
  try { kids.value = (await api.get<{ items: Task[] }>(p("tasks", { parent: props.task.id, limit: 200 }))).items.sort((a, b) => a.created_at.localeCompare(b.created_at)); }
  catch (e) { emit("error", explain(e)); unfolded.value = false; }
}
</script>
<template>
  <TaskRow :task="task" :child="depth > 0" :expandable="foldable && !!task.children" :expanded="unfolded" :show-parent="showParent" @toggle="toggle" />
  <div v-if="unfolded" class="wb-row-children" :aria-label="task.id + ' 的子任务'">
    <div v-if="!kids" class="wb-children-note">加载中…</div>
    <TaskBranch v-for="c in kids || []" :key="c.id" :task="c" :depth="depth + 1" foldable @error="emit('error', $event)" />
  </div>
</template>
