<script setup lang="ts">
import VerificationTable from "../components/VerificationTable.vue";
import { computed, inject, onMounted, reactive, ref } from "vue";
import { api, explain, p } from "../api";
import { href } from "../router";
import { statusText, when } from "../text";
import type { Decision, Inbox, Proposal, Task } from "../types";
import DiffView from "../components/DiffView.vue";
import FileEditor from "../components/FileEditor.vue";
import AppIcon from "../components/AppIcon.vue";

const refreshCount = inject<() => void>("refreshInbox", () => {});
const inbox = ref<Inbox | null>(null);
const error = ref("");
const flash = ref("");
async function load() {
  try { inbox.value = await api.get<Inbox>(p("inbox")); error.value = ""; } catch (e) { error.value = explain(e); }
  refreshCount();
}
onMounted(load);
const total = computed(() => inbox.value ? inbox.value.proposals.length + inbox.value.decisions.length + inbox.value.verify.length + inbox.value.drafts.length + inbox.value.stale.length : 0);
function done(msg: string) { flash.value = msg; load(); }
const summary = computed(() => {
  const i = inbox.value;
  if (!i) return [];
  return ([[i.proposals.length, "规范提案"], [i.decisions.length, "待决策"], [i.verify.length, "人工验证"], [i.drafts.length, "草稿"], [i.stale.length, "未写入的改动"]] as [number, string][]).filter(([n]) => n > 0);
});

// Proposals
const open = reactive<Record<string, { base: string; edit: string; editing: boolean; note: string; busy: boolean }>>({});
async function toggle(prop: Proposal) {
  if (open[prop.id]) { delete open[prop.id]; return; }
  try {
    const r = await api.get<{ proposal: Proposal; base: string }>(p("proposals/" + prop.id));
    open[prop.id] = { base: r.base, edit: r.proposal.content || "", editing: false, note: "", busy: false };
  } catch (e) { error.value = explain(e); }
}
async function review(prop: Proposal, approve: boolean) {
  const s = open[prop.id];
  if (!approve && !s?.note.trim()) { error.value = "驳回时写一句原因，作者才知道怎么改"; return; }
  s && (s.busy = true);
  try {
    const body: Record<string, unknown> = { approve, note: s?.note || "" };
    if (approve && s?.editing && s.edit !== prop.content) body.content = s.edit;
    await api.post(p("proposals/" + prop.id + "/review"), body);
    delete open[prop.id];
    done(approve ? `${prop.id} 已批准，下次 sync 写入 ${prop.path}` : `${prop.id} 已驳回`);
  } catch (e) { error.value = explain(e); s && (s.busy = false); }
}

// Decisions
const answers = reactive<Record<string, { choice: string; other: string; reason: string; persist: boolean }>>({});
function answer(d: Decision) {
  return (answers[d.id] ||= { choice: d.recommendation || "", other: "", reason: "", persist: d.suggest_persist });
}
async function decide(d: Decision) {
  const a = answer(d);
  const choice = a.choice === "__other" ? a.other.trim() : a.choice;
  if (!choice) { error.value = "选一个选项，或写下你的答案"; return; }
  try {
    const r = await api.post<{ proposal?: Proposal }>(p("decisions/" + d.id + "/decide"), { choice, reason: a.reason, persist: a.persist });
    delete answers[d.id];
    done(`${d.id} 已决定` + (r.proposal ? `，下次 sync 写入 ${r.proposal.path}` : ""));
  } catch (e) { error.value = explain(e); }
}

// Human verification, in batches
const picked = reactive<Record<string, boolean>>({});
const notes = reactive<Record<string, string>>({});
const sharedNote = ref("");
const pickedVerify = computed(() => (inbox.value?.verify || []).filter((t) => picked[t.id]));
async function verify(pass: boolean) {
  const items = pickedVerify.value;
  if (!pass && items.some((t) => !(notes[t.id] || sharedNote.value).trim())) { error.value = "退回需要写明问题：填在每项下面，或填共用说明"; return; }
  try {
    const r = await api.post<{ results: { task: string; status?: string; error?: string }[] }>(p("reviews"), {
      reviews: items.map((t) => ({ task: t.id, pass, note: notes[t.id] || sharedNote.value })),
    });
    const failed = r.results.filter((x) => x.error);
    items.forEach((t) => { delete picked[t.id]; delete notes[t.id]; });
    sharedNote.value = "";
    if (failed.length) error.value = failed.map((x) => x.task + "：" + x.error).join("；");
    done(`${r.results.length - failed.length} 项已${pass ? "通过" : "退回"}`);
  } catch (e) { error.value = explain(e); }
}
function pickAll(list: Task[], on: boolean) { list.forEach((t) => (picked[t.id] = on)); }

// Drafts
const pickedDrafts = computed(() => (inbox.value?.drafts || []).filter((t) => picked[t.id]));
async function confirmDrafts() {
  const errs: string[] = [];
  for (const t of pickedDrafts.value) {
    try { await api.post(p("tasks/" + t.id + "/confirm"), { note: "收件箱确认" }); delete picked[t.id]; } catch (e) { errs.push(t.id + "：" + explain(e)); }
  }
  if (errs.length) error.value = errs.join("；");
  done("已确认所选草稿");
}
async function cancelDraft(t: Task) {
  const reason = prompt(`取消 ${t.id}「${t.definition.title}」的原因：`);
  if (!reason) return;
  try { await api.post(p("tasks/" + t.id + "/cancel"), { reason }); done(`${t.id} 已取消`); } catch (e) { error.value = explain(e); }
}

const editing = ref<string | null>(null);
async function dismiss(x: Proposal) {
  try { await api.post(p("proposals/" + x.id + "/review"), { approve: false, note: "过期后不再需要" }); done(`${x.id} 已移出收件箱`); } catch (e) { error.value = explain(e); }
}
</script>

<template>
  <header class="wb-page-header">
    <div>
      <h1>收件箱</h1>
      <p v-if="inbox" class="wb-intro"><template v-if="total"><strong>{{ total }} 项</strong>等你处理<template v-for="[n, label] in summary" :key="label"><span class="wb-dot">·</span>{{ label }} {{ n }}</template></template><template v-else>都处理完了</template></p>
    </div>
    <div class="wb-header-actions"><a class="button ghost" href="#/tasks"><AppIcon name="list" />全部任务</a></div>
  </header>
  <div v-if="inbox?.direction_notice" class="wb-banner warn" role="note"><span>{{ inbox.direction_notice }}</span><a class="button small" :href="href('/direction')">去填写方向</a></div>
  <div v-if="error" class="wb-banner error" role="alert"><span>{{ error }}</span><button class="small" @click="error = ''">知道了</button></div>
  <div v-if="flash" class="wb-banner ok" role="status"><span>{{ flash }}</span></div>
  <div v-if="!inbox" class="wb-empty">加载中…</div>
  <section v-else-if="!total" class="wb-empty"><AppIcon name="check" /><h3>没有等你处理的事</h3><p>Agent loop 正在按方向推进；想看进展，去 <a href="#/tasks">任务</a> 或 <a href="#/direction">方向与演进</a>。</p></section>
  <template v-else>

    <section class="wb-content-section" v-if="inbox.proposals.length" aria-labelledby="h-prop">
      <div class="wb-section-header"><h2 id="h-prop">规范提案</h2><span class="tiny-count">{{ inbox.proposals.length }}</span></div>
      <div v-for="x in inbox.proposals" :key="x.id" class="card">
        <div class="row">
          <div class="grow">
            <h3>{{ x.title }}</h3>
            <div class="muted small">{{ x.id }} · <code>{{ x.path }}</code> · {{ x.delete ? "删除文件" : x.base_hash ? "修改" : "新文件" }} · {{ x.author.name }}（{{ x.author.kind === "agent" ? "Agent" : "人" }}）· {{ when(x.created) }}<template v-if="x.task"> · 来自 <a :href="href('/tasks/' + x.task)">{{ x.task }}</a></template></div>
          </div>
          <button @click="toggle(x)">{{ open[x.id] ? "收起" : "审阅" }}</button>
        </div>
        <p v-if="x.reason" class="pre" style="margin:8px 0 0">{{ x.reason }}</p>
        <div v-if="open[x.id]" class="stack" style="margin-top:10px">
          <DiffView v-if="!open[x.id].editing" :before="open[x.id].base" :after="x.content || ''" />
          <textarea v-else v-model="open[x.id].edit" class="mono" aria-label="修改后的内容" spellcheck="false"></textarea>
          <div class="row">
            <input v-model="open[x.id].note" class="grow" placeholder="给作者的说明（驳回时必填）" aria-label="审阅说明" />
            <button v-if="!x.delete" @click="open[x.id].editing = !open[x.id].editing">{{ open[x.id].editing ? "看改动" : "改一下再批准" }}</button>
            <button class="danger" :disabled="open[x.id].busy" @click="review(x, false)">驳回</button>
            <button class="primary" :disabled="open[x.id].busy" @click="review(x, true)">批准</button>
          </div>
        </div>
      </div>
    </section>

    <section class="wb-content-section" v-if="inbox.decisions.length" aria-labelledby="h-dec">
      <div class="wb-section-header"><h2 id="h-dec">待决策</h2><span class="tiny-count">{{ inbox.decisions.length }}</span></div>
      <div v-for="d in inbox.decisions" :key="d.id" class="card">
        <h3>{{ d.question }}</h3>
        <div class="muted small">{{ d.id }} · {{ d.auto ? "AEL 自动提出（任务反复退回）" : "由 " + d.asked_by.name + " 提出" }} · {{ when(d.asked_at) }}<template v-if="d.task"> · 任务 <a :href="href('/tasks/' + d.task)">{{ d.task }}</a>（决定后任务继续）</template><template v-else> · 关于项目本身</template></div>
        <p v-if="d.context" class="pre">{{ d.context }}</p>
        <fieldset style="border:0;padding:0;margin:8px 0">
          <legend class="sr-only" style="position:absolute;left:-9999px">选项</legend>
          <label v-for="o in d.options || []" :key="o.key" class="row" style="align-items:flex-start;margin-bottom:6px">
            <input v-model="answer(d).choice" type="radio" :name="d.id" :value="o.key" style="margin-top:5px" />
            <span><strong>{{ o.title }}</strong> <span v-if="o.key === d.recommendation" class="tag info">提出者建议</span><span v-if="o.detail" class="muted">：{{ o.detail }}</span></span>
          </label>
          <label class="row" style="margin-bottom:6px"><input v-model="answer(d).choice" type="radio" :name="d.id" value="__other" /><span>{{ d.options?.length ? "其他：" : "你的答案：" }}</span><input v-model="answer(d).other" class="grow" :disabled="answer(d).choice !== '__other'" aria-label="其他答案" /></label>
        </fieldset>
        <div class="row">
          <input v-model="answer(d).reason" class="grow" placeholder="理由（会写进决策记录）" aria-label="理由" />
          <label v-if="!d.auto" class="row small" title="写进仓库 .ael/decisions，之后的 Agent 会读到"><input v-model="answer(d).persist" type="checkbox" />影响后续编码，写入仓库<span v-if="d.suggest_persist" class="muted">（提出者建议写入）</span></label>
          <button class="primary" @click="decide(d)">决定</button>
        </div>
      </div>
    </section>

    <section class="wb-content-section" v-if="inbox.verify.length" aria-labelledby="h-ver">
      <div class="wb-section-header"><h2 id="h-ver">人工验证</h2><span class="tiny-count">{{ inbox.verify.length }}</span></div>
      <div class="row" style="margin-bottom:8px">
        <label class="row"><input type="checkbox" :checked="pickedVerify.length === inbox.verify.length" @change="pickAll(inbox.verify, ($event.target as HTMLInputElement).checked)" />全选</label>
        <input v-model="sharedNote" class="grow" placeholder="共用说明（退回时，未单独填写的项用它）" aria-label="共用说明" />
        <button :disabled="!pickedVerify.length" class="danger" @click="verify(false)">退回所选 {{ pickedVerify.length || "" }}</button>
        <button :disabled="!pickedVerify.length" class="primary" @click="verify(true)">通过所选 {{ pickedVerify.length || "" }}</button>
      </div>
      <div v-for="t in inbox.verify" :key="t.id" class="card" :class="{ selected: picked[t.id] }">
        <div class="row" style="align-items:flex-start">
          <input v-model="picked[t.id]" type="checkbox" :aria-label="'选择 ' + t.id" style="margin-top:4px" />
          <div class="grow stack">
            <div><a :href="href('/tasks/' + t.id)"><strong>{{ t.id }}</strong> {{ t.definition.title }}</a></div>
            <div v-if="t.brief" class="panel" style="padding:8px 10px">
              <div><strong>验什么：</strong>{{ t.brief.what }}</div>
              <div v-if="t.brief.how"><strong>怎么验：</strong>{{ t.brief.how }}</div>
              <div v-if="t.brief.where"><strong>看哪里：</strong>{{ t.brief.where }}</div>
            </div>
            <div v-if="t.definition.acceptance?.length" class="small"><span class="muted">验收条件：</span>{{ t.definition.acceptance.join("；") }}</div>
            <VerificationTable v-if="t.verification" :v="t.verification" compact />
            <div v-if="t.summary" class="small pre"><span class="muted">开发总结：</span>{{ t.summary }}</div>
            <div v-if="t.commits?.length" class="small muted">提交：<code v-for="c in t.commits" :key="c" style="margin-right:6px">{{ c }}</code></div>
            <input v-model="notes[t.id]" style="width:100%" placeholder="这一项的说明（退回时写明问题）" :aria-label="t.id + ' 的说明'" />
          </div>
        </div>
      </div>
    </section>

    <section class="wb-content-section" v-if="inbox.drafts.length" aria-labelledby="h-draft">
      <div class="wb-section-header"><h2 id="h-draft">待确认的草稿</h2><span class="tiny-count">{{ inbox.drafts.length }}</span></div>
      <p class="muted small" style="margin:-6px 0 12px">Agent 提出、但对不上方向或缺少验收条件的任务。确认后进入待开发。</p>
      <div class="row" style="margin-bottom:8px">
        <label class="row"><input type="checkbox" :checked="pickedDrafts.length === inbox.drafts.length" @change="pickAll(inbox.drafts, ($event.target as HTMLInputElement).checked)" />全选</label>
        <span class="grow"></span>
        <button class="primary" :disabled="!pickedDrafts.length" @click="confirmDrafts">确认所选 {{ pickedDrafts.length || "" }}</button>
      </div>
      <div v-for="t in inbox.drafts" :key="t.id" class="card" :class="{ selected: picked[t.id] }">
        <div class="row">
          <input v-model="picked[t.id]" type="checkbox" :aria-label="'选择 ' + t.id" />
          <div class="grow">
            <a :href="href('/tasks/' + t.id)"><strong>{{ t.id }}</strong> {{ t.definition.title }}</a>
            <span v-for="d in t.definition.direction || []" :key="d" class="tag" style="margin-left:6px">{{ d }}</span>
            <div class="muted small">{{ t.draft_reason }} · {{ t.created_by.name }} · {{ when(t.created_at) }}</div>
          </div>
          <a class="button" :href="href('/tasks/' + t.id, { edit: '1' })">编辑</a>
          <button class="danger" @click="cancelDraft(t)">不做</button>
        </div>
      </div>
    </section>

    <section class="wb-content-section" v-if="inbox.stale.length" aria-labelledby="h-stale">
      <div class="wb-section-header"><h2 id="h-stale">没能写入仓库的改动</h2><span class="tiny-count">{{ inbox.stale.length }}</span></div>
      <p class="muted small" style="margin:-6px 0 12px">批准后，仓库里的文件又被改过，sync 不会覆盖。请基于新版本重新编辑。</p>
      <div v-for="x in inbox.stale" :key="x.id" class="card row">
        <div class="grow"><strong>{{ x.title }}</strong><div class="muted small">{{ x.id }} · <code>{{ x.path }}</code> · {{ x.note }}</div></div>
        <button @click="dismiss(x)">不再需要</button>
        <button @click="editing = x.path">基于新版本编辑</button>
      </div>
    </section>
  </template>
  <FileEditor v-if="editing" :path="editing" @close="editing = null" @saved="editing = null; done('已保存，下次 sync 写入仓库')" />
</template>
