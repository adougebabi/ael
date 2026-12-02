<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import AppIcon from "../components/AppIcon.vue";
import { api, explain, p } from "../api";
import { go, href, route } from "../router";
import { kindText, when } from "../text";
import type { Doc, Evolution, Mirror, Proposal } from "../types";
import Markdown from "../components/Markdown.vue";
import FileEditor from "../components/FileEditor.vue";

const mirror = ref<Mirror | null>(null);
const evolution = ref<Evolution[]>([]);
const pending = ref<Proposal[]>([]);
const error = ref("");
const filter = ref("");
const tab = computed(() => route.value.query.get("tab") || "specs");
const editing = ref<string | null>(null);
const creating = ref(false);
async function load() {
  try {
    [mirror.value, evolution.value, pending.value] = await Promise.all([
      api.get<Mirror>(p("knowledge")), api.get<Evolution[]>(p("evolution")), api.get<Proposal[]>(p("proposals", { status: "approved,open" })),
    ]);
  } catch (e) { error.value = explain(e); }
}
onMounted(load);
const docs = computed(() => (mirror.value?.docs || []).filter((d) => (tab.value === "specs" ? d.kind === "spec" : d.kind !== "spec")).filter((d) => !filter.value || (d.title + d.path + d.body).toLowerCase().includes(filter.value.toLowerCase())));
const grouped = computed(() => {
  const g: Record<string, Doc[]> = {};
  for (const d of docs.value) {
    const dir = d.kind === "spec" ? d.path.replace(/^\.ael\/specs\/?/, "").split("/").slice(0, -1).join("/") || "（根目录）" : d.kind === "correction" ? "纠偏记录" : "决策";
    (g[dir] ||= []).push(d);
  }
  return Object.entries(g).sort(([a], [b]) => a.localeCompare(b));
});
const current = computed(() => mirror.value?.docs.find((d) => d.path === route.value.query.get("path")) || null);
const pendingFor = (path: string) => pending.value.filter((x) => x.path === path);
const template = "---\npaths: []\nsummary: \n---\n\n# 标题\n\n规则写在这里。\n";
function saved() { editing.value = null; creating.value = false; load(); }
</script>
<template>
  <header class="wb-page-header">
    <div><h1>规范与决策</h1><p class="wb-lead">找到当前有效的约定，也知道它为什么这样设计。仓库里的 <code>.ael/</code> 是唯一来源。</p></div>
    <div class="wb-header-actions"><button class="primary" @click="creating = true"><AppIcon name="plus" />新建</button></div>
  </header>
  <div class="tabs" role="tablist">
    <button v-for="[id, label] in [['specs', '规范'], ['decisions', '决策与纠偏'], ['evolution', '项目演进']]" :key="id" role="tab" :aria-selected="tab === id" :class="{ on: tab === id }" @click="go('/knowledge', { tab: id })">{{ label }}</button>
  </div>
  <div v-if="error" class="wb-banner error" role="alert">{{ error }}</div>
  <div v-if="mirror && !mirror.snapshot" class="note">这个项目还没有同步过。在项目仓库里运行 <code>ael sync</code> 后，规范会出现在这里。</div>
  <div v-if="mirror?.issues.length" class="note"><strong>{{ mirror.issues.length }} 个知识文件有问题</strong>（这些文件没有生效，不能当作没有规范）：<div v-for="i in mirror.issues" :key="i.path + i.code" class="small"><code>{{ i.path }}</code> {{ i.code }}：{{ i.message }}</div></div>
  <div v-if="pending.length && tab !== 'evolution'" class="note">{{ pending.filter((x) => x.status === 'approved').length }} 个已批准的改动等待下次 <code>ael sync</code> 写入仓库<template v-if="pending.some((x) => x.status === 'open')">；{{ pending.filter((x) => x.status === 'open').length }} 个提案在<a href="#/inbox">收件箱</a>等你审阅</template>。</div>

  <template v-if="tab === 'evolution'">
    <p class="muted small">只记录方向、规范、决策和纠偏文件的变化；任务进展在<a href="#/tasks">任务</a>里看。</p>
    <div v-for="e in evolution" :key="e.seq" class="card">
      <div class="muted small">{{ when(e.at) }} · {{ e.pushed_by }}<template v-if="e.commit"> · <code>{{ e.commit }}</code></template></div>
      <div v-if="e.baseline">首次同步，{{ e.files }} 个文件</div>
      <div v-for="c in e.changes" :key="c.path" class="row small">
        <span class="tag" :class="{ ok: c.change === 'added', bad: c.change === 'removed', info: c.change === 'modified' }">{{ { added: "新增", modified: "修改", removed: "删除" }[c.change] }}</span>
        <span class="tag">{{ kindText[c.kind || ""] || "" }}</span>
        <a v-if="c.change !== 'removed'" :href="href('/knowledge', { tab: c.kind === 'spec' ? 'specs' : 'decisions', path: c.path })">{{ c.title || c.path }}</a><span v-else>{{ c.path }}</span>
        <span v-if="c.proposal" class="muted">来自 {{ c.proposal }}</span><span v-else class="muted">直接在仓库中修改</span>
      </div>
    </div>
    <div v-if="!evolution.length" class="empty">还没有变化记录</div>
  </template>

  <div v-else class="split">
    <nav class="panel side" aria-label="文件列表">
      <input v-model="filter" placeholder="筛选" aria-label="筛选" style="width:100%;margin-bottom:6px" />
      <template v-for="[dir, list] in grouped" :key="dir">
        <div class="group">{{ dir }}</div>
        <a v-for="d in list" :key="d.path" :href="href('/knowledge', { tab, path: d.path })" :class="{ on: current?.path === d.path }">
          {{ d.title }} <span v-if="d.status !== 'current' && d.status !== 'accepted'" class="tag">{{ d.status }}</span><span v-if="pendingFor(d.path).length" class="tag warn">有改动</span>
        </a>
      </template>
      <div v-if="!docs.length" class="empty small">没有文件</div>
    </nav>
    <div>
      <div v-if="!current" class="card empty">从左侧选择一个文件</div>
      <div v-else class="card">
        <div class="row" style="align-items:flex-start">
          <div class="grow"><span class="tag">{{ kindText[current.kind] }}</span> <span class="tag" :class="current.status === 'current' || current.status === 'accepted' ? 'ok' : ''">{{ current.status }}</span> <code class="small muted">{{ current.path }}</code></div>
          <button @click="editing = current.path">编辑</button>
        </div>
        <p v-if="current.summary" class="muted" style="margin:8px 0 0">{{ current.summary }}</p>
        <p class="small muted" style="margin:6px 0 0">适用：<template v-if="current.paths?.length"><code v-for="x in current.paths" :key="x" style="margin-right:6px">{{ x }}</code></template><template v-else>整个项目</template><template v-if="current.date"> · {{ current.date }}</template><template v-if="current.superseded_by"> · 已被 {{ current.superseded_by }} 取代</template></p>
        <div v-for="x in pendingFor(current.path)" :key="x.id" class="note" style="margin-top:10px">{{ x.id }}「{{ x.title }}」{{ x.status === "approved" ? "已批准，等待 sync 写入" : "等待审阅" }}</div>
        <hr style="border:0;border-top:1px solid var(--line);margin:12px 0" />
        <Markdown :src="current.body" />
      </div>
    </div>
  </div>
  <FileEditor v-if="editing" :path="editing" @close="editing = null" @saved="saved" />
  <FileEditor v-if="creating" :template="template" @close="creating = false" @saved="saved" />
</template>
