<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import { statusText, when } from "../text";
import type { Decision, Definition, Mirror, Task, TaskEvent } from "../types";
import TaskForm from "../components/TaskForm.vue";

const props = defineProps<{ id: string }>();
const task = ref<Task | null>(null);
const events = ref<TaskEvent[]>([]);
const decisions = ref<Decision[]>([]);
const mirror = ref<Mirror | null>(null);
const error = ref("");
const editing = ref(route.value.query.get("edit") === "1");
async function load() {
  try {
    const r = await api.get<{ task: Task; events: TaskEvent[]; decisions: Decision[] }>(p("tasks/" + encodeURIComponent(props.id)));
    task.value = r.task; events.value = [...r.events].reverse(); decisions.value = r.decisions; error.value = "";
  } catch (e) { error.value = explain(e); }
}
onMounted(async () => { load(); try { mirror.value = await api.get<Mirror>(p("knowledge")); } catch {} });
const open = computed(() => task.value && task.value.status !== "done" && task.value.status !== "cancelled");
async function act(action: string, body: Record<string, unknown>) {
  try { await api.post(p("tasks/" + props.id + "/" + action), body); load(); } catch (e) { error.value = explain(e); }
}
function cancel() { const reason = prompt("取消原因："); if (reason) act("cancel", { reason }); }
function back() { const reason = prompt("退回原因（写明具体问题）："); if (reason) act("back", { reason }); }
async function save(def: Definition, reason: string) {
  try { await api.put(p("tasks/" + props.id), { definition: def, reason }); editing.value = false; go("/tasks/" + props.id); load(); } catch (e) { error.value = explain(e); }
}
function followUp() {
  const t = task.value!;
  const title = prompt(`基于 ${t.id} 的新任务标题：`);
  if (!title) return;
  api.post<Task>(p("tasks"), { title, origin: t.id, direction: t.definition.direction, paths: t.definition.paths }).then((x) => go("/tasks/" + x.id)).catch((e) => (error.value = explain(e)));
}
const kindText: Record<string, string> = { create: "创建", import: "导入", take: "领取", release: "放下", done: "开发完成", pass: "验证通过", back: "退回", ask: "提出决策", decide: "决策", verified: "人工验证通过", confirm: "确认草稿", cancel: "取消", edit: "修改定义" };
</script>
<template>
  <p><a href="#/tasks">← 任务</a></p>
  <div v-if="error" class="alert">{{ error }}</div>
  <template v-if="task">
    <div class="row" style="align-items:flex-start">
      <h1 class="grow">{{ task.id }} {{ task.definition.title }}</h1>
      <template v-if="open">
        <button v-if="task.status === 'draft'" class="primary" @click="act('confirm', { note: '' })">确认草稿</button>
        <button v-if="task.status === 'verifying' || task.status === 'human_verify'" @click="back">退回</button>
        <button @click="editing = true">编辑</button>
        <button class="danger" @click="cancel">取消任务</button>
      </template>
      <button v-else @click="followUp">基于它新建任务</button>
    </div>
    <div class="row" style="margin-bottom:14px">
      <span class="tag info">{{ statusText[task.status] }}</span>
      <span v-for="d in task.definition.direction || []" :key="d" class="tag">{{ d }}</span>
      <span v-if="task.bounces" class="tag bad">退回 {{ task.bounces }} 次</span>
      <span v-if="task.definition.human_verify" class="tag warn">需要人工验证</span>
      <span class="muted small">由 {{ task.created_by.name }} 创建于 {{ when(task.created_at) }}<template v-if="task.claim"> · {{ task.claim.actor.name }} 正在{{ task.claim.role === "verify" ? "验证" : "开发" }}</template></span>
    </div>
    <div v-if="task.draft_reason" class="note">草稿原因：{{ task.draft_reason }}</div>
    <div class="split side-right">
      <div class="stack">
        <div class="card">
          <h3>目标</h3><p class="pre" style="margin:0">{{ task.definition.goal || "（未填写）" }}</p>
          <h3 style="margin-top:12px">验收条件</h3>
          <ul v-if="task.definition.acceptance?.length" style="margin:0;padding-left:20px"><li v-for="a in task.definition.acceptance" :key="a">{{ a }}</li></ul>
          <p v-else class="muted" style="margin:0">（未填写）</p>
          <p v-if="task.definition.paths?.length" class="small muted" style="margin:10px 0 0">路径：<code v-for="x in task.definition.paths" :key="x" style="margin-right:6px">{{ x }}</code></p>
          <p v-if="task.definition.origin" class="small" style="margin:6px 0 0">来源任务：<a :href="href('/tasks/' + task.definition.origin)">{{ task.definition.origin }}</a></p>
          <p v-if="task.definition.ref" class="small muted" style="margin:6px 0 0">外部标识：{{ task.definition.ref }}</p>
        </div>
        <div v-if="task.summary || task.commits?.length || task.brief" class="card">
          <h3>最近的结果</h3>
          <p v-if="task.summary" class="pre" style="margin:0 0 8px">{{ task.summary }}</p>
          <p v-if="task.commits?.length" class="small">提交：<code v-for="c in task.commits" :key="c" style="margin-right:6px">{{ c }}</code></p>
          <div v-if="task.brief" class="panel" style="padding:8px 10px"><div><strong>验什么：</strong>{{ task.brief.what }}</div><div v-if="task.brief.how"><strong>怎么验：</strong>{{ task.brief.how }}</div><div v-if="task.brief.where"><strong>看哪里：</strong>{{ task.brief.where }}</div></div>
        </div>
        <div v-for="d in decisions" :key="d.id" class="card">
          <h3>{{ d.id }} {{ d.question }}</h3>
          <p v-if="d.status === 'decided'" style="margin:0">→ <strong>{{ d.options?.find((o) => o.key === d.choice)?.title || d.choice }}</strong><span v-if="d.reason" class="muted">：{{ d.reason }}</span> <span class="muted small">（{{ d.decided_by?.name }}，{{ when(d.decided_at) }}{{ d.persist ? "，已写入仓库" : "" }}）</span></p>
          <p v-else style="margin:0"><a href="#/inbox">在收件箱中等待决定</a></p>
        </div>
      </div>
      <div class="card">
        <h3>记录</h3>
        <ol class="timeline">
          <li v-for="e in events" :key="e.seq">
            <div class="small"><strong>{{ kindText[e.kind] || e.kind }}</strong> <span class="muted">{{ e.actor.name }} · {{ when(e.at) }}</span></div>
            <div v-if="e.to" class="small muted">{{ e.from ? statusText[e.from] + " → " : "" }}{{ statusText[e.to] }}</div>
            <div v-if="e.note" class="small pre">{{ e.kind === "take" ? (e.note === "verify" ? "作为验证者" : "作为开发者") : e.note }}</div>
          </li>
        </ol>
      </div>
    </div>
  </template>
  <TaskForm v-if="editing && task" :title="'编辑 ' + task.id" :initial="task.definition" :items="mirror?.direction?.items || []" with-reason @close="editing = false; go('/tasks/' + id)" @submit="save" />
</template>
