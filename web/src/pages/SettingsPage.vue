<script setup lang="ts">
import { onMounted, ref } from "vue";
import { api, explain, p, project } from "../api";
import { when } from "../text";
import type { Project, TokenInfo } from "../types";

defineProps<{ projects: Project[] }>();
const emit = defineEmits<{ created: [Project] }>();
const tokens = ref<TokenInfo[]>([]);
const error = ref("");
const label = ref("");
const issued = ref("");
const newID = ref("");
const newName = ref("");
async function load() { try { tokens.value = await api.get<TokenInfo[]>(p("tokens")); } catch (e) { error.value = explain(e); } }
onMounted(load);
async function issue(kind: string) {
  error.value = "";
  try { const r = await api.post<{ token: string }>(p("tokens"), { kind, label: label.value }); issued.value = r.token; label.value = ""; load(); } catch (e) { error.value = explain(e); }
}
async function revoke(t: TokenInfo) {
  if (!confirm(`吊销 ${t.label} 的 token？使用它的 Agent 会立即失去访问。`)) return;
  try { await api.del(p("tokens/" + t.id)); load(); } catch (e) { error.value = explain(e); }
}
async function create() {
  try { emit("created", await api.post<Project>("/api/projects", { id: newID.value, name: newName.value })); newID.value = ""; newName.value = ""; } catch (e) { error.value = explain(e); }
}
const origin = location.origin;
</script>
<template>
  <header class="wb-page-header">
    <div><h1>项目设置</h1><p class="wb-lead">接入项目、发放 token、管理项目。</p></div>
  </header>
  <div v-if="error" class="wb-banner error" role="alert">{{ error }}</div>
  <div class="card">
    <h3>接入项目 {{ project }}</h3>
    <pre class="markdown" style="background:var(--code);padding:10px;border-radius:6px;overflow-x:auto">ael init --server {{ origin }} --project {{ project }}
ael login &lt; agent.token
ael sync        # 然后提交 .ael/ 和 AGENTS.md / CLAUDE.md</pre>
  </div>
  <div class="card">
    <h3>Token</h3>
    <p class="small muted" style="margin-top:0">Agent token 的名字会出现在任务记录里；Agent 不能审批、决策或做人工验证。个人 token 让你在命令行里以自己的身份操作。</p>
    <div v-if="issued" class="note"><div>只显示这一次，请保存：</div><code style="word-break:break-all">{{ issued }}</code> <button class="link" @click="issued = ''">已保存</button></div>
    <div class="row" style="margin-bottom:10px"><input v-model="label" placeholder="Agent 名字，例如 agent-dev" aria-label="Agent 名字" /><button class="primary" :disabled="!label" @click="issue('agent')">发 Agent token</button><button @click="issue('human')">发我的个人 token</button></div>
    <table class="list">
      <thead><tr><th>名字</th><th>类型</th><th class="wide">发放</th><th></th></tr></thead>
      <tbody><tr v-for="t in tokens" :key="t.id"><td>{{ t.label }}</td><td>{{ t.kind === "agent" ? "Agent" : "个人" }}</td><td class="wide small muted">{{ t.created_by }} · {{ when(t.created) }}</td><td><span v-if="t.revoked" class="tag as-control">已吊销</span><button v-else class="small danger" @click="revoke(t)">吊销</button></td></tr></tbody>
    </table>
  </div>
  <div class="card" style="max-width:420px">
    <h3>新建项目</h3>
    <label class="field"><span>项目 ID</span><input v-model="newID" /></label>
    <label class="field"><span>显示名称</span><input v-model="newName" /></label>
    <button :disabled="!newID" @click="create">创建</button>
  </div>
</template>
