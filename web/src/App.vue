<script setup lang="ts">
import { computed, onMounted, onUnmounted, provide, ref, watch } from "vue";
import { api, ApiError, explain, p, project, setCSRF } from "./api";
import { go, route } from "./router";
import type { Inbox, Project } from "./types";
import AppIcon from "./components/AppIcon.vue";
import Login from "./pages/Login.vue";
import InboxPage from "./pages/InboxPage.vue";
import TasksPage from "./pages/TasksPage.vue";
import TaskPage from "./pages/TaskPage.vue";
import KnowledgePage from "./pages/KnowledgePage.vue";
import DirectionPage from "./pages/DirectionPage.vue";
import SettingsPage from "./pages/SettingsPage.vue";

const state = ref<"loading" | "login" | "ready">("loading");
const user = ref("");
const projects = ref<Project[]>([]);
const inboxCount = ref(0);
const error = ref("");
const newID = ref("");
const newName = ref("");

async function start() {
  try {
    const me = await api.get<{ actor: { name: string }; csrf: string }>("/api/me");
    setCSRF(me.csrf);
    user.value = me.actor.name;
    projects.value = await api.get<Project[]>("/api/projects");
    let saved = "";
    try { saved = localStorage.getItem("ael-project") || ""; } catch {}
    project.value = projects.value.find((x) => x.id === saved)?.id || projects.value[0]?.id || "";
    state.value = "ready";
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) state.value = "login";
    else { error.value = explain(e); state.value = "login"; }
  }
}
async function refreshInbox() {
  if (state.value !== "ready" || !project.value) return;
  try {
    const i = await api.get<Inbox>(p("inbox"));
    inboxCount.value = i.proposals.length + i.decisions.length + i.verify.length + i.drafts.length + i.stale.length;
  } catch {}
}
provide("refreshInbox", refreshInbox);
watch(project, (v, old) => {
  try { localStorage.setItem("ael-project", v); } catch {}
  // A task id or file path belongs to the previous project: go back to the list.
  if (old && (route.value.id || route.value.query.size)) go("/" + route.value.page);
  refreshInbox();
});
watch(() => route.value.page + route.value.id, refreshInbox);
let timer = 0;
onMounted(() => { start(); timer = window.setInterval(refreshInbox, 60000); });
onUnmounted(() => clearInterval(timer));

async function logout() { try { await api.post("/api/logout"); } catch {} location.reload(); }
async function createProject() {
  error.value = "";
  try {
    const x = await api.post<Project>("/api/projects", { id: newID.value, name: newName.value });
    projects.value.push(x); project.value = x.id; newID.value = ""; newName.value = "";
  } catch (e) { error.value = explain(e); }
}

const nav = [
  ["inbox", "收件箱", "check"], ["tasks", "任务", "list"], ["knowledge", "规范与决策", "book"],
  ["direction", "方向", "evolution"], ["settings", "设置", "settings"],
];
const page = computed(() => route.value.page);
</script>

<template>
  <div v-if="state === 'loading'" class="empty">加载中…</div>
  <Login v-else-if="state === 'login'" :error="error" @done="start" />
  <template v-else>
    <header class="top">
      <span class="brand">AEL</span>
      <select v-if="projects.length" v-model="project" aria-label="项目">
        <option v-for="x in projects" :key="x.id" :value="x.id">{{ x.name }}</option>
      </select>
      <nav class="nav" aria-label="主导航">
        <a v-for="[id, label, icon] in nav" :key="id" :href="'#/' + id" :class="{ on: page === id }" :aria-current="page === id ? 'page' : undefined">
          <AppIcon :name="icon" :size="16" />{{ label }}<span v-if="id === 'inbox' && inboxCount" class="count" :aria-label="inboxCount + ' 项待处理'">{{ inboxCount }}</span>
        </a>
      </nav>
      <span class="muted small who">{{ user }}</span>
      <button class="link" @click="logout">退出</button>
    </header>
    <main class="main">
      <div v-if="!projects.length" class="card" style="max-width:420px">
        <h2 style="margin-top:0">创建第一个项目</h2>
        <div v-if="error" class="alert">{{ error }}</div>
        <label class="field"><span>项目 ID（小写字母、数字、短横线，用于 ael init --project）</span><input v-model="newID" /></label>
        <label class="field"><span>显示名称</span><input v-model="newName" /></label>
        <button class="primary" @click="createProject">创建</button>
      </div>
      <div v-else :key="project">
        <!-- A keyed element (a keyed <template> is not enough) so every page remounts and reloads when the project changes. -->
        <InboxPage v-if="page === 'inbox'" />
        <TaskPage v-else-if="page === 'tasks' && route.id" :id="route.id" />
        <TasksPage v-else-if="page === 'tasks'" />
        <KnowledgePage v-else-if="page === 'knowledge'" />
        <DirectionPage v-else-if="page === 'direction'" />
        <SettingsPage v-else-if="page === 'settings'" :projects="projects" @created="(x: Project) => { projects.push(x); project = x.id; }" />
        <div v-else class="empty">没有这个页面。<a href="#/inbox">回到收件箱</a></div>
      </div>
    </main>
  </template>
</template>
