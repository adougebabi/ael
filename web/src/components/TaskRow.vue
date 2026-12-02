<script setup lang="ts">
import { computed } from "vue";
import { href } from "../router";
import { statusText, when } from "../text";
import type { Status, Task } from "../types";
import AppIcon from "./AppIcon.vue";

const props = defineProps<{ task: Task; child?: boolean; expandable?: boolean; expanded?: boolean; showParent?: boolean }>();
defineEmits<{ toggle: [] }>();
const tone = (s: Status) => (s === "done" ? "done" : s === "cancelled" ? "" : s === "human_verify" || s === "waiting_decision" || s === "draft" ? "amber" : "blue");
const c = computed(() => props.task.children);
// Progress counts finished work against what is still meant to be done.
const planned = computed(() => (c.value ? c.value.total - c.value.cancelled : 0));
const subtitle = computed(() => {
  const t = props.task;
  if (t.status === "draft" && t.draft_reason) return t.draft_reason;
  if (c.value?.open) return `等 ${c.value.open} 个子任务完成`;
  return t.summary || t.definition.goal || "";
});
const owner = computed(() => {
  const t = props.task;
  if (t.claim && new Date(t.claim.until) > new Date()) return { name: t.claim.actor.name, role: t.claim.role === "verify" ? "验证中" : "开发中" };
  if (t.status === "human_verify" || t.status === "waiting_decision" || t.status === "draft") return { name: "你", role: "" };
  if (t.status === "done" || t.status === "cancelled") return { name: when(t.done_at || t.updated_at), role: "" };
  return { name: "待接手", role: "" };
});
</script>
<template>
  <div class="wb-task-row">
    <div class="wb-task-main">
      <button v-if="expandable" class="wb-task-expand" :aria-expanded="expanded" :aria-label="(expanded ? '收起 ' : '展开 ') + task.id + ' 的子任务'" @click="$emit('toggle')"><AppIcon :name="expanded ? 'chevron' : 'chevron-right'" /></button>
      <span v-else class="wb-task-icon"><AppIcon :name="c ? 'branch' : 'workbench'" /></span>
      <div class="wb-task-info">
        <a class="wb-task-title" :href="href('/tasks/' + task.id)"><span class="muted" style="font-weight:500;margin-right:6px">{{ task.id }}</span>{{ task.definition.title }}</a>
        <div v-if="showParent && task.definition.parent" class="wb-task-subtitle"><AppIcon name="branch" :size="12" /> 属于 <a :href="href('/tasks/' + task.definition.parent)">{{ task.definition.parent }}</a></div>
        <div v-if="subtitle" class="wb-task-subtitle" :class="{ blocked: task.status === 'draft' }">{{ subtitle }}</div>
      </div>
    </div>
    <div class="wb-row-status">
      <span class="row" style="gap:6px"><span class="tag" :class="tone(task.status)">{{ statusText[task.status] }}</span><span v-if="task.bounces" class="tag red" title="退回次数">退回 {{ task.bounces }}</span></span>
      <span v-if="c" class="wb-mini-progress" :title="`子任务完成 ${c.done}/${planned}`"><span class="wb-progress-track"><i v-for="i in Math.min(planned, 8)" :key="i" :class="{ done: i <= Math.round((c.done / Math.max(planned, 1)) * Math.min(planned, 8)) }"></i></span>{{ c.done }}/{{ planned }}</span>
      <span v-else-if="!child && task.definition.direction?.length" class="wb-mini-progress">{{ task.definition.direction.join(" · ") }}</span>
    </div>
    <div class="wb-row-owner"><span class="avatar" :class="{ gray: owner.name === '待接手' || owner.role === '' }">{{ owner.name.slice(0, 1).toUpperCase() }}</span><span>{{ owner.name }}<small v-if="owner.role" class="muted"> · {{ owner.role }}</small></span></div>
    <a class="wb-row-open" :href="href('/tasks/' + task.id)" :aria-label="'打开 ' + task.id"><AppIcon name="chevron-right" /></a>
  </div>
</template>
