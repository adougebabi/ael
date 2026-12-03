<script setup lang="ts">
// A styled single-choice menu that replaces native <select> dropdowns, whose
// open list the browser draws in its own style. The trigger is a button; the
// default slot can replace its content (the project card uses this).
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import AppIcon from "./AppIcon.vue";

export type Choice = { value: string; label: string; hint?: string };
const props = defineProps<{ modelValue: string; options: Choice[]; label: string; placeholder?: string; triggerClass?: string; align?: "left" | "right" }>();
const emit = defineEmits<{ "update:modelValue": [string] }>();

const open = ref(false);
const active = ref(0);
const root = ref<HTMLElement>();
const trigger = ref<HTMLButtonElement>();
const list = ref<HTMLElement>();
const uid = "sm-" + Math.random().toString(36).slice(2, 8);
const current = computed(() => props.options.find((o) => o.value === props.modelValue));

function onOutside(e: Event) { if (!root.value?.contains(e.target as Node)) close(false); }
watch(open, (v) => {
  if (v) document.addEventListener("pointerdown", onOutside, true);
  else document.removeEventListener("pointerdown", onOutside, true);
});
onBeforeUnmount(() => document.removeEventListener("pointerdown", onOutside, true));

async function show() {
  if (!props.options.length) return;
  active.value = Math.max(0, props.options.findIndex((o) => o.value === props.modelValue));
  open.value = true;
  await nextTick();
  list.value?.focus();
  list.value?.querySelector(".active")?.scrollIntoView({ block: "nearest" });
}
function close(refocus = true) { open.value = false; if (refocus) trigger.value?.focus(); }
function pick(o: Choice) { if (o.value !== props.modelValue) emit("update:modelValue", o.value); close(); }
function move(to: number) {
  active.value = Math.min(props.options.length - 1, Math.max(0, to));
  nextTick(() => list.value?.querySelector(".active")?.scrollIntoView({ block: "nearest" }));
}
function onTriggerKey(e: KeyboardEvent) {
  if (["ArrowDown", "ArrowUp", "Enter", " "].includes(e.key)) { e.preventDefault(); show(); }
}
function onListKey(e: KeyboardEvent) {
  const keys: Record<string, () => void> = {
    ArrowDown: () => move(active.value + 1), ArrowUp: () => move(active.value - 1),
    Home: () => move(0), End: () => move(props.options.length - 1),
    Enter: () => pick(props.options[active.value]), " ": () => pick(props.options[active.value]),
    Escape: () => close(), Tab: () => close(false),
  };
  const f = keys[e.key];
  if (!f) return;
  if (e.key !== "Tab") e.preventDefault();
  f();
}
</script>

<template>
  <div ref="root" class="wb-select" :class="{ open }">
    <button ref="trigger" type="button" :class="triggerClass || 'wb-select-trigger'" aria-haspopup="listbox" :aria-expanded="open" :aria-controls="open ? uid : undefined" :aria-label="label" @click="open ? close() : show()" @keydown="onTriggerKey">
      <slot :current="current"><span class="wb-select-value" :class="{ placeholder: !current }">{{ current?.label ?? placeholder ?? "" }}</span></slot>
      <AppIcon name="chevron" class="wb-select-chevron" />
    </button>
    <ul v-if="open" :id="uid" ref="list" class="wb-popover wb-select-menu" :class="align === 'right' ? 'right' : ''" role="listbox" :aria-label="label" :aria-activedescendant="uid + '-' + active" tabindex="-1" @keydown="onListKey">
      <li v-for="(o, i) in options" :id="uid + '-' + i" :key="o.value" role="option" :aria-selected="o.value === modelValue" :class="{ active: i === active, selected: o.value === modelValue }" @click="pick(o)" @mousemove="active = i">
        <span class="wb-select-option"><span>{{ o.label }}</span><small v-if="o.hint">{{ o.hint }}</small></span>
        <AppIcon v-if="o.value === modelValue" name="check" />
      </li>
    </ul>
  </div>
</template>
