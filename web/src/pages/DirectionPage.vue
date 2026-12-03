<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import { body, statusText, when } from "../text";
import type { Mirror, Proposal, Report, Task } from "../types";
import Markdown from "../components/Markdown.vue";
import FileEditor from "../components/FileEditor.vue";
import Modal from "../components/Modal.vue";
import SelectMenu from "../components/SelectMenu.vue";

const mirror = ref<Mirror | null>(null);
const tasks = ref<Task[]>([]);
const reports = ref<Report[]>([]);
const error = ref("");
const editing = ref(false);
// A direction saved on the dashboard waits for `ael sync` to reach the repository.
const saved = ref<Proposal | null>(null);
const showSaved = ref(true);
const tab = computed(() => route.value.query.get("tab") || "direction");
const reportID = computed(() => route.value.query.get("report") || "");
const report = computed(() => reports.value.find((r) => r.id === reportID.value) || null);
const since = ref(new Date(Date.now() - 7 * 864e5).toISOString().slice(0, 10));
async function load() {
  try {
    const [m, t, r, ps] = await Promise.all([api.get<Mirror>(p("knowledge")), api.get<{ items: Task[] }>(p("tasks", { status: "ready,developing,verifying,human_verify,waiting_decision,draft", limit: 200 })), api.get<Report[]>(p("reports")), api.get<Proposal[]>(p("proposals", { status: "approved" }))]);
    mirror.value = m; tasks.value = t.items; reports.value = r;
    saved.value = ps.filter((x) => x.path === ".ael/direction.md" && !x.delete).at(-1) || null;
  } catch (e) { error.value = explain(e); }
}
onMounted(load);
const items = computed(() => mirror.value?.direction?.items || []);
const openFor = (id: string) => tasks.value.filter((t) => t.definition.direction?.includes(id));
const unanchored = computed(() => tasks.value.filter((t) => !t.definition.direction?.some((d) => items.value.some((i) => i.id === d && !i.excluded))));
async function makeReport() {
  try { const r = await api.post<Report>(p("reports"), { since: new Date(since.value + "T00:00:00").toISOString() }); reports.value.unshift(r); go("/direction", { tab: "reports", report: r.id }); } catch (e) { error.value = explain(e); }
}

// Corrections: where it drifted, why, the lesson and the rule it becomes.
const correcting = ref(false);
const c = ref({ title: "", drift: "", cause: "", lesson: "", rule: "", paths: "", direction: [] as string[] });
const done = ref("");
async function correct() {
  try {
    const x = await api.post<{ path: string }>(p("corrections"), { ...c.value, paths: c.value.paths.split(/[,，\s]+/).filter(Boolean), report: reportID.value });
    correcting.value = false; done.value = `纠偏已记录，下次 sync 写入 ${x.path}。如果教训需要落成规范，接着去「规范与决策」编辑对应规范。`;
    c.value = { title: "", drift: "", cause: "", lesson: "", rule: "", paths: "", direction: [] };
  } catch (e) { error.value = explain(e); }
}
</script>
<template>
  <header class="wb-page-header">
    <div><h1>方向与演进</h1><p class="wb-lead">大方向由人定；Agent 在方向内迭代。定期对照报告检查是否走偏，偏了就记录纠偏。</p></div>
  </header>
  <div class="tabs" role="tablist">
    <button v-for="[id, label] in [['direction', '方向锚点'], ['reports', '周期报告']]" :key="id" role="tab" :aria-selected="tab === id" :class="{ on: tab === id }" @click="go('/direction', { tab: id })">{{ label }}</button>
  </div>
  <div v-if="error" class="wb-banner error" role="alert">{{ error }}</div>
  <div v-if="done" class="wb-banner ok" role="status">{{ done }}</div>

  <template v-if="tab === 'direction'">
    <div v-if="saved" class="wb-banner warn" role="note"><span>方向已保存为 {{ saved.id }}「{{ saved.title }}」（{{ when(saved.created) }}），还没写入仓库：在项目仓库运行 <code>ael sync</code> 并提交后生效，Agent 才会按新方向工作。</span><button class="small" @click="showSaved = !showSaved">{{ showSaved ? "看仓库当前版本" : "看已保存的版本" }}</button></div>
    <div v-if="mirror && !mirror.direction && !saved" class="card empty">项目还没有方向锚点。<button class="primary" @click="editing = true">编写方向</button></div>
    <div v-else-if="mirror?.direction || saved" class="split side-right">
      <div class="card">
        <div class="row"><span class="muted small grow">.ael/direction.md · {{ saved && showSaved ? "已保存、等待写入仓库的版本" : "由人编写；Agent 只能在方向内工作" }}</span><button @click="editing = true">编辑</button></div>
        <Markdown v-if="saved && showSaved" :src="body(saved.content || '')" />
        <Markdown v-else-if="mirror?.direction" :src="body(mirror.direction.body)" />
      </div>
      <div class="stack">
        <div class="card">
          <h3>进行中的工作</h3>
          <div v-for="it in items.filter((x) => !x.excluded)" :key="it.id" class="row small" style="margin:4px 0">
            <a class="grow" :href="href('/tasks', { direction: it.id })">{{ it.id }} {{ it.title }}</a>
            <span class="tag" :class="openFor(it.id).length ? 'info' : ''">{{ openFor(it.id).length }}</span>
          </div>
          <div v-if="unanchored.length" class="note small" style="margin:10px 0 0">{{ unanchored.length }} 个进行中的任务对不上方向条目</div>
        </div>
        <div class="card"><h3>觉得走偏了？</h3><p class="small muted" style="margin:0 0 8px">记下偏在哪里、为什么偏，并把教训落成规则，后面的 loop 就不会再犯。</p><button @click="correcting = true">记录纠偏</button></div>
      </div>
    </div>
  </template>

  <template v-else>
    <div class="card row">
      <span>生成从</span><input v-model="since" type="date" aria-label="开始日期" /><span>到现在的报告</span>
      <button class="primary" @click="makeReport">生成报告</button>
      <span class="grow"></span>
      <SelectMenu :model-value="reportID" label="历史报告" placeholder="历史报告" :options="reports.map((r) => ({ value: r.id, label: r.id, hint: r.since.slice(0, 10) + ' ~ ' + r.until.slice(0, 10) }))" @update:model-value="(v: string) => go('/direction', { tab: 'reports', report: v })" />
    </div>
    <div v-if="report" class="stack">
      <div class="row"><h2 class="grow">{{ report.id }}：{{ report.since.slice(0, 10) }} ~ {{ when(report.until) }}</h2><button @click="correcting = true">基于这份报告记录纠偏</button></div>
      <div v-if="report.signals.length" class="card"><h3>值得看一眼</h3><ul style="margin:0;padding-left:20px"><li v-for="s in report.signals" :key="s">{{ s }}</li></ul><p class="small muted" style="margin:6px 0 0">这些是机械提示，不是结论。</p></div>
      <div class="card">
        <h3>方向进展</h3>
        <div v-for="d in report.direction.filter((x) => !x.item.excluded)" :key="d.item.id" style="margin-bottom:8px">
          <div><strong>{{ d.item.id }} {{ d.item.title }}</strong> <span class="muted small">完成 {{ d.done.length }} · 进行中 {{ d.open.length }}</span></div>
          <div v-for="t in d.done" :key="t.id" class="small">✓ <a :href="href('/tasks/' + t.id)">{{ t.id }} {{ t.title }}</a></div>
        </div>
      </div>
      <div v-if="report.unanchored.length" class="card"><h3>对不上方向的工作</h3><div v-for="t in report.unanchored" :key="t.id" class="small"><a :href="href('/tasks/' + t.id)">{{ t.id }} {{ t.title }}</a> <span class="muted">{{ statusText[t.status] }}</span></div></div>
      <div class="card"><h3>loop 数据</h3><div class="row small">
        <span>新建 {{ report.loop.created }}</span><span>完成 {{ report.loop.done }}</span><span>退回 {{ report.loop.bounces }}</span><span>升级给人 {{ report.loop.escalations }}</span><span>人工通过 {{ report.loop.human_passed }}</span><span>人工退回 {{ report.loop.human_back }}</span>
        <span>知识变化 {{ report.knowledge.reduce((n, e) => n + e.changes.length, 0) }}</span><span>新决策 {{ report.decided.length }}</span><span>待决策 {{ report.open_decisions }}</span>
      </div></div>
      <div v-if="report.decided.length" class="card"><h3>本期决策</h3><div v-for="d in report.decided" :key="d.id" class="small">{{ d.id }} {{ d.question }} → <strong>{{ d.options?.find((o) => o.key === d.choice)?.title || d.choice }}</strong></div></div>
    </div>
    <div v-else-if="!reports.length" class="empty">还没有报告。报告按需生成，不会定时运行。</div>
  </template>

  <FileEditor v-if="editing" :path="'.ael/direction.md'" :template="''" @close="editing = false" @saved="editing = false; load()" />
  <Modal v-if="correcting" title="记录纠偏" @close="correcting = false">
    <label class="field"><span>标题</span><input v-model="c.title" placeholder="例如：提前做了远程协作" /></label>
    <label class="field"><span>偏在哪里（必填）</span><textarea v-model="c.drift"></textarea></label>
    <label class="field"><span>为什么会偏（必填）</span><textarea v-model="c.cause"></textarea></label>
    <label class="field"><span>教训</span><textarea v-model="c.lesson"></textarea></label>
    <label class="field"><span>落成的规则（写进了哪条规范或方向）</span><textarea v-model="c.rule"></textarea></label>
    <label class="field"><span>相关路径（逗号分隔，留空表示整个项目）</span><input v-model="c.paths" /></label>
    <div class="row small"><label v-for="it in items" :key="it.id" class="row"><input v-model="c.direction" type="checkbox" :value="it.id" />{{ it.id }}</label></div>
    <template #footer><button @click="correcting = false">取消</button><button class="primary" :disabled="!c.title || !c.drift || !c.cause" @click="correct">记录</button></template>
  </Modal>
</template>
