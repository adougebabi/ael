<script setup lang="ts">
import { ref } from "vue";
import type { Definition, DirectionItem } from "../types";
import Modal from "./Modal.vue";

const props = defineProps<{ title: string; initial?: Definition; items: DirectionItem[]; withReason?: boolean }>();
const emit = defineEmits<{ close: []; submit: [Definition, string] }>();
const d = props.initial || ({} as Definition);
const title = ref(d.title || "");
const goal = ref(d.goal || "");
const acceptance = ref((d.acceptance || []).join("\n"));
const direction = ref<string[]>([...(d.direction || [])]);
const paths = ref((d.paths || []).join(", "));
const priority = ref(d.priority || 0);
const humanVerify = ref(!!d.human_verify);
const verifyNone = ref(d.verify === "none");
const dependsOn = ref((d.depends_on || []).join(", "));
const verifyOn = ref(d.verify_on || "");
const reason = ref("");
const split = (s: string, sep: RegExp) => s.split(sep).map((x) => x.trim()).filter(Boolean);
function submit() {
  emit("submit", {
    ...d, title: title.value.trim(), goal: goal.value.trim(), acceptance: split(acceptance.value, /\n/),
    direction: direction.value, paths: split(paths.value, /[,，\s]+/), priority: Number(priority.value) || 0,
    human_verify: humanVerify.value, verify: verifyNone.value ? "none" : "agent",
    depends_on: split(dependsOn.value, /[,，\s]+/), verify_on: verifyOn.value.trim(),
  }, reason.value);
}
</script>
<template>
  <Modal :title="title || props.title" @close="emit('close')">
    <label class="field"><span>标题</span><input v-model="title" /></label>
    <label class="field"><span>目标（要解决什么、为什么）</span><textarea v-model="goal"></textarea></label>
    <label class="field"><span>验收条件（每行一条）</span><textarea v-model="acceptance"></textarea></label>
    <div class="field"><span class="muted small">对应方向</span>
      <div class="row">
        <label v-for="it in items.filter((x) => !x.excluded)" :key="it.id" class="row small" style="margin-right:10px"><input v-model="direction" type="checkbox" :value="it.id" />{{ it.id }} {{ it.title }}</label>
        <span v-if="!items.length" class="muted small">项目还没有同步方向锚点</span>
      </div>
    </div>
    <div class="row">
      <label class="field grow"><span>涉及路径（逗号分隔，用于匹配规范）</span><input v-model="paths" placeholder="web/src/forms, internal/hub" /></label>
      <label class="field" style="width:120px"><span>优先级</span><input v-model="priority" type="number" /></label>
    </div>
    <div class="row">
      <label class="field grow"><span>依赖（这些任务完成后才能开始，逗号分隔）</span><input v-model="dependsOn" placeholder="T-3, T-5" /></label>
      <label class="field" style="width:160px"><span>验证位置</span><input v-model="verifyOn" placeholder="例如 mac" /></label>
    </div>
    <div class="row">
      <label class="row"><input v-model="humanVerify" type="checkbox" />需要人工验证</label>
      <label class="row"><input v-model="verifyNone" type="checkbox" />小改动，不需要 Agent 验证</label>
    </div>
    <label v-if="withReason" class="field" style="margin-top:10px"><span>修改原因</span><input v-model="reason" /></label>
    <template #footer><button @click="emit('close')">取消</button><button class="primary" :disabled="!title.trim()" @click="submit">保存</button></template>
  </Modal>
</template>
