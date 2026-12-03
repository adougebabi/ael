<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { api, explain, p } from "../api";
import type { Proposal } from "../types";
import Modal from "./Modal.vue";
import DiffView from "./DiffView.vue";

// Edits one knowledge file. A person's change is approved at once and
// written into the repository by the next `ael sync`.
const props = defineProps<{ path?: string; template?: string }>();
const emit = defineEmits<{ close: []; saved: [Proposal] }>();
const path = ref(props.path || "");
const original = ref("");
const exists = ref(false);
const baseHash = ref("");
const content = ref("");
const title = ref("");
const reason = ref("");
const pending = ref<Proposal[]>([]);
const error = ref("");
const busy = ref(false);
const showDiff = ref(false);
const isNew = !props.path;
// Typing before the file arrives would be overwritten by it, so the editor
// stays read-only until then.
const loaded = ref(isNew);

onMounted(async () => {
  if (isNew) { content.value = props.template || ""; return; }
  try {
    const f = await api.get<{ content: string; exists: boolean; hash: string; pending: Proposal[] }>(p("knowledge/file", { path: path.value }));
    // Start from the newest saved change sync has not written yet; saving
    // again replaces it on the server.
    const saved = f.pending.filter((x) => x.status === "approved" && !x.delete && x.base_hash === f.hash).at(-1);
    const start = saved ? saved.content || "" : f.content;
    original.value = start; content.value = start; exists.value = f.exists; baseHash.value = f.hash; pending.value = f.pending;
    loaded.value = true;
  } catch (e) { error.value = explain(e); }
});
const savedPending = computed(() => pending.value.filter((x) => x.status === "approved"));
const openPending = computed(() => pending.value.filter((x) => x.status !== "approved"));
const changed = computed(() => content.value !== original.value);
async function save(del = false) {
  error.value = "";
  if (!title.value.trim()) { error.value = "写一句话说明这次改动"; return; }
  busy.value = true;
  try {
    const prop = await api.post<Proposal>(p("proposals"), { path: path.value.trim(), content: del ? "" : content.value, delete: del, base_hash: baseHash.value, title: title.value, reason: reason.value });
    emit("saved", prop);
  } catch (e) { error.value = explain(e); } finally { busy.value = false; }
}
</script>
<template>
  <Modal :title="isNew ? '新建知识文件' : '编辑 ' + path" @close="emit('close')">
    <div v-if="error" class="alert" role="alert">{{ error }}</div>
    <div v-if="savedPending.length" class="note">已保存的改动 {{ savedPending.map((x) => x.id + "「" + x.title + "」").join("、") }} 还没写入仓库，在项目仓库运行 <code>ael sync</code> 后写入。下面是包含它的最新内容，再次保存会替换它。</div>
    <div v-if="openPending.length" class="note">还有 {{ openPending.length }} 个提案（{{ openPending.map((x) => x.id).join("、") }}）在收件箱等你审阅。</div>
    <label v-if="isNew" class="field"><span>路径（.ael/specs/… 或 .ael/decisions/…，以 .md 结尾）</span><input v-model="path" placeholder=".ael/specs/web/forms.md" /></label>
    <div class="row" style="margin-bottom:8px"><button v-if="!isNew" :disabled="!loaded" :class="{ primary: showDiff }" @click="showDiff = !showDiff">{{ showDiff ? "返回编辑" : "查看改动" }}</button><span class="muted small grow">front matter 只需写和默认值不同的字段，例如 paths、summary。</span></div>
    <DiffView v-if="showDiff" :before="original" :after="content" />
    <textarea v-else v-model="content" class="mono" aria-label="文件内容" spellcheck="false" :readonly="!loaded" :placeholder="loaded ? '' : '加载中…'"></textarea>
    <label class="field" style="margin-top:10px"><span>改动说明（必填，会出现在项目演进里）</span><input v-model="title" placeholder="例如：表单错误提示统一放在字段下方" /></label>
    <label class="field"><span>理由（可选）</span><input v-model="reason" /></label>
    <template #footer>
      <button v-if="exists" class="danger" :disabled="busy" @click="save(true)">删除文件</button>
      <span class="grow"></span>
      <button @click="emit('close')">取消</button>
      <button class="primary" :disabled="busy || !loaded || (!isNew && !changed) || !path" @click="save()">保存，下次 sync 写入仓库</button>
    </template>
  </Modal>
</template>
