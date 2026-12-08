<script setup lang="ts">
import type { Verification } from "../types";
defineProps<{ v: Verification; compact?: boolean }>();
const resultText: Record<string, string> = { pass: "通过", fail: "失败", skip: "跳过" };
const resultTag: Record<string, string> = { pass: "ok", fail: "red", skip: "" };
</script>
<template>
  <div class="stack" style="gap:6px">
    <div class="small muted">Agent 验证{{ v.pass ? "通过" : "退回" }} · {{ v.by.name }} · {{ new Date(v.at).toLocaleString() }}</div>
    <table v-if="v.checks?.length" class="list" :style="compact ? 'font-size:13px' : ''">
      <thead><tr><th style="width:64px">结果</th><th>检查项</th><th>细节</th></tr></thead>
      <tbody>
        <tr v-for="(c, i) in v.checks" :key="i">
          <td><span class="tag" :class="resultTag[c.result]">{{ resultText[c.result] || c.result }}</span></td>
          <td>{{ c.name }}</td>
          <td class="pre">{{ c.detail || "" }}</td>
        </tr>
      </tbody>
    </table>
    <div v-if="v.uncovered?.length" class="small"><span class="tag amber">未验证</span> {{ v.uncovered.join("；") }}</div>
    <div v-if="v.evidence?.length" class="small muted">证据：<code v-for="x in v.evidence" :key="x" style="margin-right:6px">{{ x }}</code></div>
  </div>
</template>
