<script setup lang="ts">
import { computed } from "vue";
import { diffLines, type DiffLine } from "../text";
const props = defineProps<{ before: string; after: string }>();
// Show changed lines with three lines of context; fold long unchanged runs.
const rows = computed(() => {
  const lines = diffLines(props.before, props.after);
  const keep = lines.map(() => false);
  lines.forEach((l, i) => { if (l.kind !== "same") for (let k = Math.max(0, i - 3); k <= Math.min(lines.length - 1, i + 3); k++) keep[k] = true; });
  const out: (DiffLine | { gap: number })[] = [];
  let skipped = 0;
  lines.forEach((l, i) => {
    if (keep[i]) { if (skipped) { out.push({ gap: skipped }); skipped = 0; } out.push(l); } else skipped++;
  });
  if (skipped) out.push({ gap: skipped });
  return out;
});
const changed = computed(() => rows.value.some((r) => "kind" in r && r.kind !== "same"));
</script>
<template>
  <div class="diff" role="region" aria-label="改动对照">
    <template v-for="(r, i) in rows" :key="i">
      <span v-if="'gap' in r" class="gap">… {{ r.gap }} 行未改动</span>
      <div v-else :class="r.kind"><span class="n">{{ r.a || "" }}</span><span class="n">{{ r.b || "" }}</span><span>{{ (r.kind === "add" ? "+ " : r.kind === "del" ? "- " : "  ") + r.text }}</span></div>
    </template>
    <span v-if="!changed" class="gap">内容没有变化</span>
  </div>
</template>
