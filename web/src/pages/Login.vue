<script setup lang="ts">
import { ref } from "vue";
import { api, ApiError, explain } from "../api";
const props = defineProps<{ error?: string }>();
const emit = defineEmits<{ done: [] }>();
const username = ref("");
const password = ref("");
const message = ref(props.error || "");
const busy = ref(false);
async function submit() {
  busy.value = true; message.value = "";
  try { await api.post("/api/login", { username: username.value, password: password.value }); emit("done"); }
  catch (e) { message.value = e instanceof ApiError && e.status === 401 ? "用户名或密码不对" : explain(e); } finally { busy.value = false; }
}
</script>
<template>
  <form class="card login" @submit.prevent="submit">
    <h1>AEL 登录</h1>
    <div v-if="message" class="alert" role="alert">{{ message }}</div>
    <label class="field"><span>用户名</span><input v-model="username" autocomplete="username" autofocus /></label>
    <label class="field"><span>密码</span><input v-model="password" type="password" autocomplete="current-password" /></label>
    <button class="primary" type="submit" :disabled="busy || !username || !password">登录</button>
    <p class="muted small">账号由运维在服务器上创建：<code>ael server user add NAME</code></p>
  </form>
</template>
