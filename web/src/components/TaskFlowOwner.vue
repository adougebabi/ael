<script setup lang="ts">
// Task flow and owner: who may take this task's next responsibility. Single
// keeps define/analysis/execute/repair (and verify unless opened) with one
// runner; multi leaves every step open. Writes go to the server, which
// re-checks the revision and the caller's role.
import { computed, ref } from 'vue';
import { api, ApiError, remoteProject } from '../api';
import { stamp } from '../display';
import { toast } from '../toast';

const props = defineProps<{ taskId: string; summary: any; revision: string }>();
const emit = defineEmits<{ changed: [] }>();
const flow = computed(() => props.summary?.flow || null);
const owner = computed(() => props.summary?.owner || null);
const role = computed(() => remoteProject.value?.role || '');
const canUnbind = computed(() => !!owner.value && (role.value === 'admin' || role.value === 'reviewer'));
const canChangeFlow = computed(() => role.value === 'admin' || role.value === 'executor');
const mode = ref<'' | 'unbind' | 'flow'>('');
const reason = ref('');
const nextMode = ref('single');
const nextVerify = ref('owner');
const confirmedStopped = ref(false);
const error = ref('');
const busy = ref(false);
let lastBody = '';
let requestKey = '';

const flowLabel = computed(() => {
  if (!flow.value) return '';
  if (flow.value.mode === 'multi') return '多执行者：各阶段由任一可用执行者领取';
  return flow.value.verify === 'open' ? '单执行者：开发由负责人完成，验收可由其他执行者领取' : '单执行者：开发与验收都由负责人完成';
});
const ownerSource = computed(() => owner.value?.source === 'created' ? '创建时绑定' : '首次领取时绑定');

function open(kind: 'unbind' | 'flow') {
  mode.value = kind;
  error.value = '';
  if (kind === 'flow' && flow.value) {
    nextMode.value = flow.value.mode === 'single' ? 'multi' : 'single';
    nextVerify.value = flow.value.verify === 'open' ? 'open' : 'owner';
  }
}
function close() { mode.value = ''; error.value = ''; }
async function submit() {
  if (!mode.value) return;
  const body: Record<string, any> = { action: mode.value, id: props.taskId, reason: reason.value.trim(), remote_revision: props.revision };
  if (mode.value === 'unbind') body.confirmed_stopped = confirmedStopped.value;
  else body.flow = { mode: nextMode.value, verify: nextMode.value === 'single' ? nextVerify.value : 'open' };
  const signature = JSON.stringify(body);
  if (signature !== lastBody) { requestKey = crypto.randomUUID(); lastBody = signature; }
  busy.value = true;
  error.value = '';
  try {
    await api('/api/action', { ...body, request_key: requestKey });
    toast(mode.value === 'unbind' ? '已解除绑定；下一个领取的执行者成为负责人' : '已更新流程类型；任务定义未改变');
    mode.value = ''; reason.value = ''; confirmedStopped.value = false; lastBody = '';
    emit('changed');
  } catch (e) {
    const code = e instanceof ApiError ? e.code : '';
    error.value = code === 'REVISION_CONFLICT' ? '任务已变化，已刷新当前状态，请核对后重新提交。'
      : code === 'FORBIDDEN' ? '只有项目审核者或管理员可以解除绑定；流程类型由执行者或管理员修改。'
      : code ? `操作被拒绝（${code}）。` : '没有收到服务端回执，结果未知。可直接再次提交：沿用同一请求，不会重复记录。';
    if (code) emit('changed');
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <section v-if="flow" class="wb-queue" aria-label="流程与负责人" data-testid="task-flow-owner">
    <div class="wb-queue-head">
      <span class="avatar gray">{{ owner ? owner.runner.slice(0, 1).toUpperCase() : '·' }}</span>
      <div>
        <strong v-if="owner">负责人 {{ owner.runner }}</strong>
        <strong v-else>{{ flow.mode === 'single' ? '尚无负责人' : '不绑定负责人' }}</strong>
        <p>{{ flowLabel }}<template v-if="owner"> · {{ ownerSource }}于 {{ stamp(owner.since) }}</template></p>
      </div>
    </div>
    <p v-if="flow.mode === 'single' && !owner" class="wb-queue-note">下一个领取的执行者成为负责人，之后的开发步骤只由它领取。</p>
    <p v-else-if="owner" class="wb-queue-note">其他执行者不会领到这个任务。负责人失联时，由审核者解除绑定，再由其他执行者接手。</p>
    <div v-if="!mode && (canUnbind || canChangeFlow)" class="actions">
      <button v-if="canUnbind" class="small" @click="open('unbind')">解除绑定</button>
      <button v-if="canChangeFlow" class="small" @click="open('flow')">更改流程</button>
    </div>
    <form v-if="mode" class="wb-queue-form" @submit.prevent="submit">
      <template v-if="mode === 'flow'">
        <label>流程类型
          <select v-model="nextMode" aria-label="流程类型"><option value="single">单执行者</option><option value="multi">多执行者</option></select>
        </label>
        <label v-if="nextMode === 'single'">验收
          <select v-model="nextVerify" aria-label="验收"><option value="owner">由负责人验收</option><option value="open">允许其他执行者验收</option></select>
        </label>
      </template>
      <label v-else class="check"><input v-model="confirmedStopped" type="checkbox" /> 我已确认原负责人已停止工作</label>
      <label>原因<input v-model="reason" required maxlength="500" aria-label="原因" :placeholder="mode === 'unbind' ? '例如：原会话已结束，改由 Bot 接手' : '例如：拆给多个执行者并行处理'" /></label>
      <p class="secondary">{{ mode === 'unbind' ? '负责人正在执行的步骤会被收回；未勾选确认时，记录为原执行状态未知。' : '只改变谁可以领取，不改变任务定义和已有检查结果。改为多执行者会释放当前负责人。' }}</p>
      <div class="actions"><button type="button" :disabled="busy" @click="close">取消</button><button class="primary small" :disabled="busy || !reason.trim()">{{ mode === 'unbind' ? '确认解除' : '确认更改' }}</button></div>
    </form>
    <p v-if="error" class="wb-banner error" role="alert">{{ error }}</p>
  </section>
</template>
