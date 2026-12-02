<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from "vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import type { Definition, Mirror, Status, Task } from "../types";
import TaskForm from "../components/TaskForm.vue";
import AppIcon from "../components/AppIcon.vue";
import TaskRow from "../components/TaskRow.vue";

const groups: [string, Status[]][] = [
  ["未完成", ["draft", "ready", "developing", "verifying", "waiting_decision", "human_verify"]],
  ["推进中", ["ready", "developing", "verifying"]],
  ["等人处理", ["draft", "waiting_decision", "human_verify"]],
  ["已完成", ["done"]], ["已取消", ["cancelled"]], ["全部", []],
];
const group = ref(Number(route.value.query.get("g") || 0));
const direction = ref(route.value.query.get("direction") || "");
const q = ref(route.value.query.get("q") || "");
const offset = ref(0);
const items = ref<Task[]>([]);
const total = ref(0);
const counts = ref<number[]>([]);
const error = ref("");
const mirror = ref<Mirror | null>(null);
const creating = ref(false);
const limit = 50;
// "未完成" and "全部" show top-level tasks, and big tasks unfold into their
// subtasks. The narrower tabs and searches list every matching task,
// subtasks included, so nothing waiting there hides under its parent.
const grouped = (i: number) => (i === 0 || i === groups.length - 1) && !q.value.trim();
const flat = computed(() => !grouped(group.value));

const query = (i: number, extra: Record<string, string | number>) => p("tasks", { status: groups[i][1].join(","), direction: direction.value, parent: grouped(i) ? "-" : "", q: q.value, ...extra });
async function load() {
  try {
    const r = await api.get<{ items: Task[]; total: number }>(query(group.value, { limit, offset: offset.value }));
    items.value = r.items; total.value = r.total; error.value = "";
  } catch (e) { error.value = explain(e); }
}
async function loadCounts() {
  // Counts include subtasks, so a tab's number is the work in that state.
  try { counts.value = await Promise.all(groups.map((_, i) => api.get<{ total: number }>(query(i, { limit: 1, parent: "" })).then((r) => r.total))); } catch {}
}
onMounted(async () => { load(); loadCounts(); try { mirror.value = await api.get<Mirror>(p("knowledge")); } catch {} });
watch([group, direction], () => { offset.value = 0; go("/tasks", { g: group.value ? String(group.value) : "", direction: direction.value, q: q.value }); load(); loadCounts(); });
let t = 0;
watch(q, () => { clearTimeout(t); t = window.setTimeout(() => { offset.value = 0; load(); loadCounts(); }, 250); });
watch(offset, load);

// Unfolded big tasks and their loaded subtasks.
const unfolded = reactive<Record<string, Task[] | null>>({});
async function toggle(x: Task) {
  if (x.id in unfolded) { delete unfolded[x.id]; return; }
  unfolded[x.id] = null;
  try { unfolded[x.id] = (await api.get<{ items: Task[] }>(p("tasks", { parent: x.id, limit: 200 }))).items.sort((a, b) => a.created_at.localeCompare(b.created_at)); }
  catch (e) { error.value = explain(e); delete unfolded[x.id]; }
}

async function create(def: Definition) {
  try { const x = await api.post<Task>(p("tasks"), def); creating.value = false; go("/tasks/" + x.id); } catch (e) { error.value = explain(e); }
}
const open = computed(() => counts.value[0] ?? 0);
const waiting = computed(() => counts.value[2] ?? 0);
</script>
<template>
  <header class="wb-page-header">
    <div>
      <h1>任务</h1>
      <p class="wb-intro"><strong>{{ open }} 项</strong>尚未完成<span class="wb-dot">·</span>{{ waiting }} 项等人处理</p>
    </div>
    <div class="wb-header-actions"><button class="primary" @click="creating = true"><AppIcon name="plus" />新建任务</button></div>
  </header>
  <div class="wb-work-toolbar">
    <div class="wb-status-tabs" role="tablist">
      <button v-for="(g, i) in groups" :key="g[0]" class="wb-status-tab" role="tab" :aria-selected="group === i" :class="{ selected: group === i }" @click="group = i">{{ g[0] }}<span class="tiny-count">{{ counts[i] ?? "" }}</span></button>
    </div>
    <div class="wb-toolbar-filters">
      <label class="wb-inline-search"><AppIcon name="search" /><input v-model="q" placeholder="搜索任务" aria-label="搜索任务" /></label>
      <select v-model="direction" class="wb-filter-select" aria-label="按方向筛选"><option value="">全部方向</option><option v-for="it in mirror?.direction?.items || []" :key="it.id" :value="it.id">{{ it.id }} {{ it.title }}</option></select>
    </div>
  </div>
  <div class="wb-task-list">
    <div class="wb-list-head"><span>工作事项</span><span>当前情况</span><span>负责方</span><span></span></div>
    <div v-if="error" class="alert" role="alert">{{ error }}</div>
    <template v-for="x in items" :key="x.id">
      <TaskRow :task="x" :expandable="!flat && !!x.children" :expanded="x.id in unfolded" :show-parent="flat" @toggle="toggle(x)" />
      <div v-if="x.id in unfolded" class="wb-row-children" :aria-label="x.id + ' 的子任务'">
        <div v-if="!unfolded[x.id]" class="wb-children-note">加载中…</div>
        <TaskRow v-for="c in unfolded[x.id] || []" :key="c.id" :task="c" child />
      </div>
    </template>
    <div v-if="!items.length && !error" class="wb-empty wb-list-empty">没有任务</div>
    <div v-if="!flat && items.length && total < (counts[group] ?? 0)" class="wb-list-footer"><span>这里列出 {{ total }} 个顶层任务；数字 {{ counts[group] }} 含子任务，展开大任务可以看到。</span></div>
    <div v-if="total > limit" class="wb-list-footer">
      <span class="muted small">{{ offset + 1 }}–{{ Math.min(offset + limit, total) }} / {{ total }}</span>
      <span class="spacer"></span>
      <button class="small" :disabled="offset === 0" @click="offset = Math.max(0, offset - limit)">上一页</button>
      <button class="small" :disabled="offset + limit >= total" @click="offset += limit">下一页</button>
    </div>
  </div>
  <TaskForm v-if="creating" title="新建任务" :items="mirror?.direction?.items || []" @close="creating = false" @submit="create" />
</template>
