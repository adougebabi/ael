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
  <main class="wb-login-shell">
    <div class="wb-login-card">
      <div class="wb-login-logo">a<span>e</span>l</div>
      <p class="wb-login-tagline">让 AI 开发的方向、规范、决策和验证不跑偏</p>
      <h1>登录</h1>
      <div v-if="message" class="wb-banner error" role="alert">{{ message }}</div>
      <form class="wb-login-form" @submit.prevent="submit">
        <label>用户名<input v-model="username" autocomplete="username" autofocus /></label>
        <label>密码<input v-model="password" type="password" autocomplete="current-password" /></label>
        <button class="primary" type="submit" :disabled="busy || !username || !password">登录</button>
      </form>
      <p class="wb-login-foot">账号由运维在服务器上创建：<code>ael server user add NAME</code></p>
    </div>
  </main>
</template>
