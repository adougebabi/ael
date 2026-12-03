<script setup lang="ts">
import { computed, onMounted, onUnmounted, provide, ref, watch } from "vue";
import { api, ApiError, explain, p, project, setCSRF } from "./api";
import { go, route } from "./router";
import type { Inbox, Project } from "./types";
import AppIcon from "./components/AppIcon.vue";
import SelectMenu from "./components/SelectMenu.vue";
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
const reloadKey = ref(0);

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
  ["inbox", "收件箱", "workbench"], ["tasks", "任务", "list"], ["knowledge", "规范与决策", "book"], ["direction", "方向与演进", "evolution"],
];
const titles: Record<string, string> = { inbox: "收件箱", tasks: "任务", knowledge: "规范与决策", direction: "方向与演进", settings: "项目设置" };
const page = computed(() => route.value.page);
const pageTitle = computed(() => page.value === "tasks" && route.value.id ? "任务详情" : titles[page.value] || "页面不存在");
const current = computed(() => projects.value.find((x) => x.id === project.value));
watch([pageTitle, current], () => { document.title = pageTitle.value + " · " + (current.value?.name || "AEL"); }, { immediate: true });

const mobileMenu = ref(false);
watch(() => route.value.page + route.value.id, () => { mobileMenu.value = false; });
const version = ref("");
onMounted(async () => { try { version.value = (await api.get<{ server: string }>("/api/version")).server; } catch {} });
function focusMain() { document.getElementById("main-content")?.focus(); }
</script>

<template>
  <div v-if="state === 'loading'" class="wb-empty">加载中…</div>
  <Login v-else-if="state === 'login'" :error="error" @done="start" />
  <template v-else>
    <a href="#main-content" class="wb-skip" @click.prevent="focusMain">跳到主要内容</a>
    <button v-if="mobileMenu" class="wb-scrim open" aria-label="关闭导航" @click="mobileMenu = false"></button>
    <aside class="wb-sidebar" :class="{ 'mobile-open': mobileMenu }" aria-label="项目导航">
      <a class="wb-brand" href="#/inbox" aria-label="AEL 收件箱">
        <span class="wb-brand-mark"><svg width="23" height="23" viewBox="0 0 32 32" fill="none" aria-hidden="true"><path d="m6 24 10-18 10 18M10 18h12" stroke="currentColor" stroke-width="2.8" stroke-linejoin="round"/></svg></span>
        <span class="wb-brand-name">ael<span class="wb-brand-sub">WORKSPACE</span></span>
      </a>
      <div v-if="projects.length" class="wb-project">
        <SelectMenu v-if="projects.length > 1" v-model="project" label="项目" trigger-class="wb-project-switch" :options="projects.map((x) => ({ value: x.id, label: x.name, hint: x.id }))">
          <span class="wb-project-symbol"><AppIcon name="terminal" /></span>
          <span class="wb-project-text"><strong>{{ current?.name || project }}</strong><small>切换项目</small></span>
        </SelectMenu>
        <div v-else class="wb-project-switch">
          <span class="wb-project-symbol"><AppIcon name="terminal" /></span>
          <span class="wb-project-text"><strong>{{ current?.name || project }}</strong><small>{{ project }}</small></span>
        </div>
      </div>
      <div class="wb-nav-title">项目空间</div>
      <nav class="wb-nav" aria-label="主导航">
        <a v-for="[id, label, icon] in nav" :key="id" class="wb-nav-item" :class="{ selected: page === id }" :href="'#/' + id" :aria-current="page === id ? 'page' : undefined">
          <AppIcon :name="icon" /><span>{{ label }}</span>
          <span v-if="id === 'inbox' && inboxCount" class="wb-nav-badge" :aria-label="inboxCount + ' 项待处理'">{{ inboxCount }} 待处理</span>
        </a>
      </nav>
      <div class="wb-sidebar-footer">
        <a class="wb-nav-item" :class="{ selected: page === 'settings' }" href="#/settings" :aria-current="page === 'settings' ? 'page' : undefined"><AppIcon name="settings" /><span>项目设置</span></a>
        <div class="wb-connection"><i></i>AEL Server{{ version ? " · v" + version : "" }}</div>
        <div class="wb-owner">
          <div class="wb-owner-button">
            <span class="avatar">{{ user.slice(0, 1).toUpperCase() }}</span>
            <span class="who"><strong>{{ user }}</strong><small>已登录</small></span>
            <span class="spacer"></span>
            <button class="icon-button" aria-label="退出" title="退出" @click="logout"><AppIcon name="logout" /></button>
          </div>
        </div>
      </div>
    </aside>
    <div class="wb-main-frame">
      <header class="wb-topbar">
        <button class="icon-button wb-mobile-button" aria-label="打开导航" :aria-expanded="mobileMenu" @click="mobileMenu = true"><AppIcon name="menu" /></button>
        <div class="wb-breadcrumb"><span>{{ current?.name || "AEL" }}</span><AppIcon name="chevron-right" /><span>{{ pageTitle }}</span></div>
        <span class="spacer"></span>
        <button class="icon-button" aria-label="刷新" title="刷新" @click="refreshInbox(); reloadKey++"><AppIcon name="refresh" /></button>
      </header>
      <main id="main-content" class="wb-page" tabindex="-1">
        <div v-if="!projects.length" class="wb-card" style="max-width:460px">
          <h2>创建第一个项目</h2>
          <p class="muted">项目 ID 用于 <code>ael init --project</code>。</p>
          <div v-if="error" class="alert">{{ error }}</div>
          <label class="field"><span>项目 ID（小写字母、数字、短横线）</span><input v-model="newID" /></label>
          <label class="field"><span>显示名称</span><input v-model="newName" /></label>
          <button class="primary" @click="createProject">创建</button>
        </div>
        <div v-else :key="project + ':' + reloadKey">
          <!-- A keyed element (a keyed <template> is not enough) so every page remounts and reloads when the project changes. -->
          <InboxPage v-if="page === 'inbox'" />
          <TaskPage v-else-if="page === 'tasks' && route.id" :key="route.id" :id="route.id" />
          <TasksPage v-else-if="page === 'tasks'" />
          <KnowledgePage v-else-if="page === 'knowledge'" />
          <DirectionPage v-else-if="page === 'direction'" />
          <SettingsPage v-else-if="page === 'settings'" :projects="projects" @created="(x: Project) => { projects.push(x); project = x.id; }" />
          <section v-else class="wb-empty"><h3>页面不存在</h3><p>这个地址没有对应的页面。</p><a class="button" href="#/inbox">回到收件箱</a></section>
        </div>
      </main>
    </div>
  </template>
</template>
