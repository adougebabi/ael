<script setup lang="ts">
import VerificationTable from "../components/VerificationTable.vue";
import { computed, onMounted, ref } from "vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import { statusText, when } from "../text";
import type { Decision, Definition, Mirror, Status, Task, TaskEvent } from "../types";
import TaskForm from "../components/TaskForm.vue";
import AppIcon from "../components/AppIcon.vue";

const props = defineProps<{ id: string }>();
const task = ref<Task | null>(null);
const events = ref<TaskEvent[]>([]);
const decisions = ref<Decision[]>([]);
const children = ref<Task[]>([]);
const parent = ref<Task | null>(null);
const mirror = ref<Mirror | null>(null);
const error = ref("");
const editing = ref(route.value.query.get("edit") === "1");
const splitting = ref(false);
const tab = ref<"overview" | "history">("overview");
async function load() {
  try {
    const r = await api.get<{ task: Task; events: TaskEvent[]; decisions: Decision[]; children: Task[] }>(p("tasks/" + encodeURIComponent(props.id)));
    task.value = r.task; events.value = [...r.events].reverse(); decisions.value = r.decisions; children.value = r.children || []; error.value = "";
    parent.value = null;
    if (r.task.definition.parent) parent.value = (await api.get<{ task: Task }>(p("tasks/" + encodeURIComponent(r.task.definition.parent)))).task;
  } catch (e) { error.value = explain(e); }
}
onMounted(async () => { load(); try { mirror.value = await api.get<Mirror>(p("knowledge")); } catch {} });
const open = computed(() => task.value && task.value.status !== "done" && task.value.status !== "cancelled");
const canSplit = computed(() => task.value && ["draft", "ready", "developing"].includes(task.value.status));
async function act(action: string, body: Record<string, unknown>) {
  try { await api.post(p("tasks/" + props.id + "/" + action), body); load(); } catch (e) { error.value = explain(e); }
}
function cancel() { const reason = prompt("取消原因："); if (reason) act("cancel", { reason }); }
function back() { const reason = prompt("退回原因（写明具体问题）："); if (reason) act("back", { reason }); }
async function verified() {
  const t = task.value!;
  const ask = t.status === "verifying" ? "你已经亲自验证过，直接通过（跳过 Agent 验证）并完成任务？可以写一句备注：" : "人工验证通过并完成任务？可以写一句备注：";
  const note = prompt(ask, "");
  if (note === null) return;
  try {
    const r = await api.post<{ results: { task: string; error?: string }[] }>(p("reviews"), { reviews: [{ task: t.id, pass: true, note }] });
    error.value = r.results[0]?.error || "";
    load();
  } catch (e) { error.value = explain(e); }
}
async function save(def: Definition, reason: string) {
  try { await api.put(p("tasks/" + props.id), { definition: def, reason }); editing.value = false; go("/tasks/" + props.id); load(); } catch (e) { error.value = explain(e); }
}
async function addChild(def: Definition) {
  try { await api.post<Task>(p("tasks"), { ...def, parent: props.id }); splitting.value = false; load(); } catch (e) { error.value = explain(e); }
}
function followUp() {
  const t = task.value!;
  const title = prompt(`基于 ${t.id} 的新任务标题：`);
  if (!title) return;
  api.post<Task>(p("tasks"), { title, origin: t.id, direction: t.definition.direction, paths: t.definition.paths }).then((x) => go("/tasks/" + x.id)).catch((e) => (error.value = explain(e)));
}
const tone = (s: Status) => (s === "done" ? "done" : s === "cancelled" ? "" : s === "human_verify" || s === "waiting_decision" || s === "draft" ? "amber" : "blue");
const dot = (s: Status) => (s === "done" ? "done" : s === "developing" || s === "verifying" ? "active" : s === "human_verify" || s === "waiting_decision" ? "review" : s === "draft" ? "blocked" : "");
const planned = computed(() => (task.value?.children ? task.value.children.total - task.value.children.cancelled : 0));
const kindText: Record<string, string> = { create: "创建", import: "导入", take: "领取", release: "放下", done: "开发完成", pass: "验证通过", back: "退回", ask: "提出决策", decide: "决策", verified: "人工验证通过", confirm: "确认草稿", cancel: "取消", edit: "修改定义", split: "拆分子任务", children_done: "子任务全部结束", parent: "调整上级任务" };
const situation = computed(() => {
  const t = task.value;
  if (!t) return "";
  if (t.children?.open) return `等 ${t.children.open} 个子任务完成；全部结束后自动进入整体验收。`;
  switch (t.status) {
    case "draft": return "等你确认：" + (t.draft_reason || "确认后进入待开发。");
    case "ready": return "等开发角色领取。";
    case "developing": return (t.claim?.actor.name || "开发者") + " 正在开发。";
    case "verifying": return (t.children ? "子任务已全部结束，等验证角色做整体验收。" : "等验证角色对照验收条件检查。") + "你已经亲自验过的话，可以直接点「验证通过」或「退回」。";
    case "human_verify": return "等你在收件箱里人工验证。";
    case "waiting_decision": return "等你在收件箱里做决定，之后任务继续。";
    case "done": return "已完成。";
    default: return "已取消。";
  }
});
</script>
<template>
  <a class="wb-back-line" :href="parent ? href('/tasks/' + parent.id) : '#/tasks'"><AppIcon name="chevron-left" />{{ parent ? parent.id + " " + parent.definition.title : "任务" }}</a>
  <div v-if="error" class="wb-banner error" role="alert"><span>{{ error }}</span></div>
  <template v-if="task">
    <header class="wb-detail-header">
      <div class="wb-detail-title-bar">
        <h1 class="wb-detail-title">{{ task.id }} {{ task.definition.title }}</h1>
        <div class="wb-detail-actions">
          <template v-if="open">
            <button v-if="task.status === 'draft'" class="primary" @click="act('confirm', { note: '' })">确认草稿</button>
            <button v-if="task.status === 'verifying' || task.status === 'human_verify'" @click="back">退回</button>
            <button v-if="task.status === 'verifying' || task.status === 'human_verify'" class="primary" @click="verified">验证通过</button>
            <button v-if="canSplit" @click="splitting = true"><AppIcon name="plus" />新建子任务</button>
            <button @click="editing = true">编辑</button>
            <button class="danger" @click="cancel">取消任务</button>
          </template>
          <button v-else @click="followUp">基于它新建任务</button>
        </div>
      </div>
      <div class="wb-detail-meta">
        <span class="tag" :class="tone(task.status)">{{ statusText[task.status] }}</span>
        <span v-for="d in task.definition.direction || []" :key="d" class="tag">{{ d }}</span>
        <span v-if="task.bounces" class="tag red">退回 {{ task.bounces }} 次</span>
        <span v-if="task.definition.human_verify" class="tag amber">需要人工验证</span>
        <span>{{ when(task.updated_at) }} 更新</span>
      </div>
    </header>
    <div class="wb-detail-layout">
      <div class="wb-detail-content">
        <div class="wb-detail-tabs" role="tablist">
          <button role="tab" :aria-selected="tab === 'overview'" :class="{ selected: tab === 'overview' }" @click="tab = 'overview'">概览</button>
          <button role="tab" :aria-selected="tab === 'history'" :class="{ selected: tab === 'history' }" @click="tab = 'history'">执行记录<span class="tiny-count">{{ events.length }}</span></button>
        </div>
        <template v-if="tab === 'overview'">
          <div class="wb-situation" :class="{ review: task.status === 'human_verify' || task.status === 'waiting_decision' || task.status === 'draft' }">
            <div class="wb-situation-top"><AppIcon name="workbench" />当前情况</div>
            <p>{{ situation }}</p>
          </div>
          <section v-if="task.children || canSplit" class="wb-content-section">
            <div class="wb-section-header"><h2>子任务</h2><span v-if="task.children" class="tiny-count">{{ task.children.done }}/{{ planned }}</span></div>
            <div class="wb-subtask-list">
              <div v-for="c in children" :key="c.id" class="wb-subtask-item">
                <span class="wb-subtask-status" :class="dot(c.status)"><AppIcon v-if="c.status === 'done'" name="tick" /></span>
                <div class="wb-subtask-text">
                  <a class="wb-task-title" :href="href('/tasks/' + c.id)">{{ c.id }} {{ c.definition.title }}</a>
                  <div class="wb-subtask-sub">{{ c.children ? `子任务 ${c.children.done}/${c.children.total - c.children.cancelled}` : c.summary || c.definition.goal || "" }}</div>
                </div>
                <span class="tag" :class="tone(c.status)">{{ statusText[c.status] }}</span>
              </div>
              <div v-if="!children.length" class="wb-subtask-empty">还没有子任务。任务太大、一次做不完，或者能分给几个开发角色并行时再拆。</div>
              <div class="wb-subtask-footer">
                <small>子任务全部结束后，这个任务自动进入整体验收。</small>
                <button v-if="canSplit" class="small" @click="splitting = true"><AppIcon name="plus" />新建子任务</button>
              </div>
            </div>
          </section>
          <section class="wb-content-section">
            <div class="wb-section-header"><h2>目标与验收</h2></div>
            <div class="card">
              <p class="pre" style="margin:0">{{ task.definition.goal || "（未填写目标）" }}</p>
              <h3 style="margin-top:16px">验收条件</h3>
              <ul v-if="task.definition.acceptance?.length" style="margin:6px 0 0;padding-left:20px"><li v-for="a in task.definition.acceptance" :key="a">{{ a }}</li></ul>
              <p v-else class="muted" style="margin:6px 0 0">（未填写）</p>
            </div>
          </section>
          <section v-if="task.summary || task.commits?.length || task.brief || task.verification" class="wb-content-section">
            <div class="wb-section-header"><h2>最近的结果</h2></div>
            <div class="card">
              <p v-if="task.summary" class="pre" style="margin:0 0 10px">{{ task.summary }}</p>
              <p v-if="task.commits?.length" class="small" style="margin:0 0 10px">提交：<code v-for="c in task.commits" :key="c" style="margin-right:6px">{{ c }}</code><span v-if="task.branch">分支 <code>{{ task.branch }}</code></span></p>
              <VerificationTable v-if="task.verification" :v="task.verification" style="margin-bottom:10px" />
              <div v-if="task.brief" class="wb-brief"><div><strong>验什么：</strong>{{ task.brief.what }}</div><div v-if="task.brief.how"><strong>怎么验：</strong>{{ task.brief.how }}</div><div v-if="task.brief.where"><strong>看哪里：</strong>{{ task.brief.where }}</div></div>
            </div>
          </section>
          <section v-if="decisions.length" class="wb-content-section">
            <div class="wb-section-header"><h2>决策</h2></div>
            <div v-for="d in decisions" :key="d.id" class="card">
              <h3>{{ d.id }} {{ d.question }}</h3>
              <p v-if="d.status === 'decided'" style="margin:0">→ <strong>{{ d.options?.find((o) => o.key === d.choice)?.title || d.choice }}</strong><span v-if="d.reason" class="muted">：{{ d.reason }}</span> <span class="muted small">（{{ d.decided_by?.name }}，{{ when(d.decided_at) }}{{ d.persist ? "，已写入仓库" : "" }}）</span></p>
              <p v-else style="margin:0"><a href="#/inbox">在收件箱中等待决定</a></p>
            </div>
          </section>
        </template>
        <ol v-else class="timeline" aria-label="执行记录">
          <li v-for="e in events" :key="e.seq">
            <div class="small"><strong>{{ kindText[e.kind] || e.kind }}</strong> <span class="muted">{{ e.actor.name }} · {{ when(e.at) }}</span></div>
            <div v-if="e.to" class="small muted">{{ e.from ? statusText[e.from] + " → " : "" }}{{ statusText[e.to] }}</div>
            <div v-if="e.note" class="small pre">{{ e.kind === "take" ? (e.note === "verify" ? "作为验证者" : "作为开发者") : e.note }}</div>
          </li>
        </ol>
      </div>
      <aside class="wb-detail-aside">
        <div class="wb-aside-block">
          <div class="wb-aside-title">任务信息</div>
          <div class="wb-aside-fact">状态<strong>{{ statusText[task.status] }}</strong></div>
          <div v-if="task.claim" class="wb-aside-fact">{{ task.claim.role === "verify" ? "验证者" : "开发者" }}<strong>{{ task.claim.actor.name }}</strong></div>
          <div class="wb-aside-fact">创建<strong>{{ task.created_by.name }} · {{ when(task.created_at) }}</strong></div>
          <div v-if="task.definition.priority" class="wb-aside-fact">优先级<strong>{{ task.definition.priority }}</strong></div>
          <div class="wb-aside-fact">Agent 验证<strong>{{ task.definition.verify === "none" ? "不需要" : "需要" }}</strong></div>
          <div v-if="task.definition.verify_on" class="wb-aside-fact">验证位置<strong>{{ task.definition.verify_on }}</strong></div>
          <div v-if="task.definition.ref" class="wb-aside-fact">外部标识<strong>{{ task.definition.ref }}</strong></div>
        </div>
        <div v-if="parent || task.definition.origin || task.definition.depends_on?.length" class="wb-aside-block">
          <div class="wb-aside-title">关联任务</div>
          <a v-if="parent" class="wb-aside-link" :href="href('/tasks/' + parent.id)"><AppIcon name="branch" />上级：{{ parent.id }} {{ parent.definition.title }}</a>
          <a v-if="task.definition.origin" class="wb-aside-link" :href="href('/tasks/' + task.definition.origin)"><AppIcon name="link" />来源：{{ task.definition.origin }}</a>
          <a v-for="dep in task.definition.depends_on || []" :key="dep" class="wb-aside-link" :href="href('/tasks/' + dep)"><AppIcon name="link" />依赖：{{ dep }}</a>
        </div>
        <div class="wb-aside-block">
          <div class="wb-aside-title">涉及路径</div>
          <div v-if="task.definition.paths?.length"><code v-for="x in task.definition.paths" :key="x" style="display:block;font-size:12px;margin-bottom:4px">{{ x }}</code></div>
          <div v-else class="wb-aside-empty">未填写；规范按全局匹配。</div>
        </div>
      </aside>
    </div>
  </template>
  <TaskForm v-if="editing && task" :title="'编辑 ' + task.id" :initial="task.definition" :items="mirror?.direction?.items || []" with-reason @close="editing = false; go('/tasks/' + id)" @submit="save" />
  <TaskForm v-if="splitting && task" :title="'在 ' + task.id + ' 下新建子任务'" :initial="{ title: '', direction: task.definition.direction, paths: task.definition.paths }" :items="mirror?.direction?.items || []" @close="splitting = false" @submit="addChild" />
</template>
