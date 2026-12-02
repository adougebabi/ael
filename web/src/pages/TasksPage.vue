<script setup lang="ts">
import { onMounted, ref, watch } from "vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import { statusText, when } from "../text";
import type { Definition, Mirror, Status, Task } from "../types";
import TaskForm from "../components/TaskForm.vue";

const groups: [string, Status[]][] = [
  ["进行中", ["ready", "developing", "verifying", "waiting_decision", "human_verify", "draft"]],
  ["已完成", ["done"]], ["已取消", ["cancelled"]], ["全部", []],
];
const group = ref(Number(route.value.query.get("g") || 0));
const direction = ref(route.value.query.get("direction") || "");
const q = ref(route.value.query.get("q") || "");
const offset = ref(0);
const items = ref<Task[]>([]);
const total = ref(0);
const error = ref("");
const mirror = ref<Mirror | null>(null);
const creating = ref(false);
const limit = 50;

async function load() {
  try {
    const r = await api.get<{ items: Task[]; total: number }>(p("tasks", { status: groups[group.value][1].join(","), direction: direction.value, q: q.value, limit, offset: offset.value }));
    items.value = r.items; total.value = r.total; error.value = "";
  } catch (e) { error.value = explain(e); }
}
onMounted(async () => { load(); try { mirror.value = await api.get<Mirror>(p("knowledge")); } catch {} });
watch([group, direction], () => { offset.value = 0; go("/tasks", { g: group.value ? String(group.value) : "", direction: direction.value, q: q.value }); load(); });
let t = 0;
watch(q, () => { clearTimeout(t); t = window.setTimeout(() => { offset.value = 0; load(); }, 250); });
watch(offset, load);

async function create(def: Definition) {
  try { const x = await api.post<Task>(p("tasks"), def); creating.value = false; go("/tasks/" + x.id); } catch (e) { error.value = explain(e); }
}
const tone = (s: Status) => (s === "done" ? "ok" : s === "cancelled" ? "" : s === "human_verify" || s === "waiting_decision" || s === "draft" ? "warn" : "info");
</script>
<template>
  <div class="row"><h1 class="grow">任务</h1><button class="primary" @click="creating = true">新建任务</button></div>
  <div class="tabs" role="tablist"><button v-for="(g, i) in groups" :key="g[0]" role="tab" :aria-selected="group === i" :class="{ on: group === i }" @click="group = i">{{ g[0] }}</button></div>
  <div class="row" style="margin-bottom:12px">
    <input v-model="q" class="grow" placeholder="搜索标题、目标、总结" aria-label="搜索任务" />
    <select v-model="direction" aria-label="按方向筛选"><option value="">全部方向</option><option v-for="it in mirror?.direction?.items || []" :key="it.id" :value="it.id">{{ it.id }} {{ it.title }}</option></select>
  </div>
  <div v-if="error" class="alert">{{ error }}</div>
  <div class="panel">
    <table class="list">
      <thead><tr><th>任务</th><th>状态</th><th class="wide">方向</th><th class="wide">执行者</th><th class="wide">更新</th></tr></thead>
      <tbody>
        <tr v-for="x in items" :key="x.id">
          <td><a :href="href('/tasks/' + x.id)"><strong>{{ x.id }}</strong> {{ x.definition.title }}</a><div v-if="x.summary" class="muted small" style="max-width:560px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">{{ x.summary }}</div></td>
          <td><span class="tag" :class="tone(x.status)">{{ statusText[x.status] }}</span><span v-if="x.bounces" class="tag bad" style="margin-left:4px" title="退回次数">↩{{ x.bounces }}</span></td>
          <td class="wide"><span v-for="d in x.definition.direction || []" :key="d" class="tag" style="margin-right:4px">{{ d }}</span></td>
          <td class="wide small">{{ x.claim ? x.claim.actor.name : x.created_by.kind === "agent" ? x.created_by.name : "" }}</td>
          <td class="wide small muted">{{ when(x.updated_at) }}</td>
        </tr>
        <tr v-if="!items.length"><td colspan="5" class="empty">没有任务</td></tr>
      </tbody>
    </table>
  </div>
  <div v-if="total > limit" class="row" style="margin-top:10px;justify-content:center">
    <button :disabled="offset === 0" @click="offset = Math.max(0, offset - limit)">上一页</button>
    <span class="muted small">{{ offset + 1 }}–{{ Math.min(offset + limit, total) }} / {{ total }}</span>
    <button :disabled="offset + limit >= total" @click="offset += limit">下一页</button>
  </div>
  <TaskForm v-if="creating" title="新建任务" :items="mirror?.direction?.items || []" @close="creating = false" @submit="create" />
</template>
