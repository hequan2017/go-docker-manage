<script setup>
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import AppIcon from '../components/AppIcon.vue'
import { useAuthStore } from '../store/auth'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const activeTab = ref('login')
const loginRef = ref(null)
const registerRef = ref(null)
const loginLoading = ref(false)
const registerLoading = ref(false)

const loginForm = reactive({ username: '', password: '' })
const registerForm = reactive({ username: '', nickname: '', password: '', confirm: '' })

const loginRules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}

function validateConfirm(rule, value, callback) {
  if (!value) return callback(new Error('请再次输入密码'))
  if (value !== registerForm.password) return callback(new Error('两次输入的密码不一致'))
  callback()
}

const registerRules = {
  username: [
    { required: true, message: '请输入用户名', trigger: 'blur' },
    { pattern: /^[a-zA-Z0-9_]{3,32}$/, message: '用户名为 3-32 位字母、数字或下划线', trigger: 'blur' },
  ],
  nickname: [{ max: 32, message: '昵称不超过 32 个字符', trigger: 'blur' }],
  password: [
    { required: true, message: '请输入密码', trigger: 'blur' },
    { min: 6, max: 64, message: '密码长度为 6-64 位', trigger: 'blur' },
  ],
  confirm: [{ validator: validateConfirm, trigger: 'blur' }],
}

function resolveTarget(role) {
  const fallback = role === 'admin' ? '/admin/dashboard' : '/market'
  const redirect = route.query.redirect
  if (typeof redirect !== 'string') return fallback
  if (!redirect.startsWith('/') || redirect.startsWith('//') || redirect === '/login') return fallback
  if (redirect.startsWith('/admin') && role !== 'admin') return fallback
  return redirect
}

function switchTab(tab) {
  activeTab.value = tab
}

function fillDemo() {
  activeTab.value = 'login'
  loginForm.username = 'admin'
  loginForm.password = 'admin123'
}

async function submitLogin() {
  if (!loginRef.value) return
  const valid = await loginRef.value.validate().catch(() => false)
  if (!valid) return
  loginLoading.value = true
  try {
    const data = await auth.login({
      username: loginForm.username.trim(),
      password: loginForm.password,
    })
    ElMessage.success('登录成功，欢迎回来')
    router.replace(resolveTarget(data.user?.role))
  } catch (error) {
    ElMessage.error(error?.bizMessage || '登录失败，请稍后重试')
  } finally {
    loginLoading.value = false
  }
}

async function submitRegister() {
  if (!registerRef.value) return
  const valid = await registerRef.value.validate().catch(() => false)
  if (!valid) return
  registerLoading.value = true
  let registered = false
  try {
    const username = registerForm.username.trim()
    const password = registerForm.password
    await auth.register({
      username,
      password,
      nickname: registerForm.nickname.trim() || username,
    })
    registered = true
    const data = await auth.login({ username, password })
    ElMessage.success('注册成功，已自动登录')
    router.replace(resolveTarget(data.user?.role))
  } catch (error) {
    if (registered) {
      ElMessage.success('注册成功，请使用新账号登录')
      activeTab.value = 'login'
      loginForm.username = registerForm.username.trim()
      loginForm.password = ''
    } else {
      ElMessage.error(error?.bizMessage || '注册失败，请稍后重试')
    }
  } finally {
    registerLoading.value = false
  }
}
</script>

<template>
  <div class="auth-page">
    <section class="auth-brand">
      <div class="brand-top">
        <div class="brand-mark"><AppIcon name="chip" :size="23" /></div>
        <div class="brand-name">
          <b>GPU 容器云</b>
          <span>GPU CONTAINER CLOUD</span>
        </div>
      </div>

      <div class="brand-body">
        <div class="eyebrow">即时可用的弹性算力</div>
        <h1>GPU 算力<br /><em>按小时租用</em></h1>
        <p class="brand-copy">
          从 RTX 4090 到 A100，预置 PyTorch 镜像一键拉起，专注模型训练与推理，无需运维底层环境。
        </p>

        <ul class="feature-list">
          <li>
            <span class="feature-icon"><AppIcon name="bolt" :size="20" /></span>
            <div><b>秒级交付</b><span>选择套餐即可创建实例，开箱即用</span></div>
          </li>
          <li>
            <span class="feature-icon"><AppIcon name="clock" :size="20" /></span>
            <div><b>按小时计费</b><span>停止不计费，释放时多退少补</span></div>
          </li>
          <li>
            <span class="feature-icon"><AppIcon name="shield" :size="20" /></span>
            <div><b>独立配额</b><span>GPU / CPU / 内存资源隔离，安全稳定</span></div>
          </li>
        </ul>

        <div class="brand-metrics">
          <div><b>RTX 4090 · A100</b><span>主流训练卡</span></div>
          <div><b>1 小时起</b><span>灵活计费</span></div>
          <div><b>7 × 24</b><span>在线服务</span></div>
        </div>
      </div>

      <div class="brand-foot">© 2026 GPU Container Cloud · 面向 AI 团队的 GPU 容器平台</div>
      <div class="glow glow-a" />
      <div class="glow glow-b" />
    </section>

    <section class="auth-panel">
      <div class="mobile-brand">
        <div class="brand-mark"><AppIcon name="chip" :size="21" /></div>
        <div><b>GPU 容器云</b><span>按小时租用 GPU</span></div>
      </div>

      <div class="auth-card">
        <div class="tab-switch">
          <button type="button" :class="{ active: activeTab === 'login' }" @click="switchTab('login')">登录</button>
          <button type="button" :class="{ active: activeTab === 'register' }" @click="switchTab('register')">
            注册
          </button>
        </div>

        <template v-if="activeTab === 'login'">
          <div class="card-head">
            <h2>欢迎回来</h2>
            <p>登录后即可创建 GPU 实例、查看账单与运行状态。</p>
          </div>

          <el-form
            ref="loginRef"
            :model="loginForm"
            :rules="loginRules"
            label-position="top"
            size="large"
            @submit.prevent="submitLogin"
          >
              <el-form-item label="用户名" prop="username">
                <el-input v-model="loginForm.username" placeholder="请输入用户名" autocomplete="username" />
              </el-form-item>
              <el-form-item label="密码" prop="password">
                <el-input
                  v-model="loginForm.password"
                  type="password"
                  show-password
                  placeholder="请输入密码"
                  autocomplete="current-password"
                />
              </el-form-item>
              <el-button type="primary" native-type="submit" class="submit-btn" :loading="loginLoading">
                登录控制台
              </el-button>
          </el-form>

          <div class="demo-card">
            <div class="demo-info">
              <span class="demo-label">演示账号</span>
              <span class="demo-value">admin / admin123</span>
            </div>
            <el-button link type="primary" @click="fillDemo">一键填入</el-button>
          </div>

          <p class="switch-hint">还没有账号？<button type="button" @click="switchTab('register')">立即注册</button></p>
        </template>

        <template v-else>
          <div class="card-head">
            <h2>创建账号</h2>
            <p>注册普通用户账号，即可按小时租用 GPU 资源。</p>
          </div>

          <el-form
            ref="registerRef"
            :model="registerForm"
            :rules="registerRules"
            label-position="top"
            size="large"
            @submit.prevent="submitRegister"
          >
              <el-form-item label="用户名" prop="username">
                <el-input v-model="registerForm.username" placeholder="3-32 位字母、数字或下划线" autocomplete="username" />
              </el-form-item>
              <el-form-item label="昵称" prop="nickname">
                <el-input v-model="registerForm.nickname" placeholder="选填，默认与用户名相同" />
              </el-form-item>
              <el-form-item label="密码" prop="password">
                <el-input
                  v-model="registerForm.password"
                  type="password"
                  show-password
                  placeholder="至少 6 位"
                  autocomplete="new-password"
                />
              </el-form-item>
              <el-form-item label="确认密码" prop="confirm">
                <el-input
                  v-model="registerForm.confirm"
                  type="password"
                  show-password
                  placeholder="请再次输入密码"
                  autocomplete="new-password"
                />
              </el-form-item>
              <el-button type="primary" native-type="submit" class="submit-btn" :loading="registerLoading">
                注册并登录
              </el-button>
          </el-form>

          <p class="switch-hint">已有账号？<button type="button" @click="switchTab('login')">返回登录</button></p>
        </template>

        <div class="security-note">
          <AppIcon name="shield" :size="14" />
          <span>账号密码经加密存储，请勿与他人共享凭证</span>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.auth-page {
  display: grid;
  grid-template-columns: minmax(0, 1.08fr) minmax(460px, 0.92fr);
  min-height: 100vh;
  background: #f8fafc;
}

.auth-brand {
  position: relative;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  padding: 40px 56px 32px;
  color: #e2e8f0;
  background: radial-gradient(900px 600px at 0% 0%, #1e3a8a 0%, transparent 55%),
    radial-gradient(700px 500px at 100% 100%, #4c1d95 0%, transparent 55%), #070d1a;
}

.auth-brand::before {
  content: '';
  position: absolute;
  inset: 0;
  background-image: linear-gradient(rgba(148, 163, 184, 0.06) 1px, transparent 1px),
    linear-gradient(90deg, rgba(148, 163, 184, 0.06) 1px, transparent 1px);
  background-size: 46px 46px;
  mask-image: linear-gradient(180deg, rgba(0, 0, 0, 0.8), transparent 85%);
  pointer-events: none;
}

.brand-top {
  position: relative;
  z-index: 2;
  display: flex;
  align-items: center;
  gap: 13px;
}

.brand-mark {
  width: 42px;
  height: 42px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  color: #fff;
  background: linear-gradient(135deg, #3b82f6, #7c3aed);
  box-shadow: 0 8px 22px rgba(59, 130, 246, 0.38);
  flex: none;
}

.brand-name b {
  display: block;
  color: #f8fafc;
  font-size: 16px;
  letter-spacing: 0.02em;
}

.brand-name span {
  display: block;
  margin-top: 2px;
  color: #64748b;
  font-size: 10px;
  letter-spacing: 0.16em;
}

.brand-body {
  position: relative;
  z-index: 2;
  margin: auto 0;
  padding: 56px 0 40px;
  max-width: 560px;
}

.eyebrow {
  display: inline-flex;
  align-items: center;
  padding: 6px 12px;
  border: 1px solid rgba(96, 165, 250, 0.28);
  border-radius: 999px;
  background: rgba(37, 99, 235, 0.14);
  color: #93c5fd;
  font-size: 12px;
  letter-spacing: 0.06em;
}

.brand-body h1 {
  margin-top: 22px;
  font-size: clamp(38px, 4.4vw, 58px);
  line-height: 1.12;
  letter-spacing: -0.03em;
  color: #f8fafc;
  font-weight: 700;
}

.brand-body h1 em {
  font-style: normal;
  background: linear-gradient(90deg, #60a5fa, #a78bfa);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}

.brand-copy {
  margin-top: 20px;
  max-width: 460px;
  color: #94a3b8;
  font-size: 14.5px;
  line-height: 1.8;
}

.feature-list {
  list-style: none;
  margin: 34px 0 0;
  padding: 0;
  display: grid;
  gap: 16px;
  max-width: 430px;
}

.feature-list li {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 13px 16px;
  border: 1px solid rgba(148, 163, 184, 0.14);
  border-radius: 12px;
  background: rgba(148, 163, 184, 0.06);
  backdrop-filter: blur(6px);
}

.feature-icon {
  width: 38px;
  height: 38px;
  border-radius: 10px;
  display: grid;
  place-items: center;
  color: #93c5fd;
  background: rgba(37, 99, 235, 0.2);
  border: 1px solid rgba(96, 165, 250, 0.2);
  flex: none;
}

.feature-list b {
  display: block;
  color: #f1f5f9;
  font-size: 14px;
  font-weight: 600;
}

.feature-list div span {
  display: block;
  margin-top: 3px;
  color: #94a3b8;
  font-size: 12px;
}

.brand-metrics {
  display: flex;
  gap: 34px;
  margin-top: 36px;
  padding-top: 22px;
  border-top: 1px solid rgba(148, 163, 184, 0.14);
  max-width: 460px;
}

.brand-metrics b {
  display: block;
  color: #e2e8f0;
  font-size: 15px;
  font-weight: 600;
}

.brand-metrics span {
  display: block;
  margin-top: 3px;
  color: #64748b;
  font-size: 11px;
}

.brand-foot {
  position: relative;
  z-index: 2;
  color: #475569;
  font-size: 11px;
}

.glow {
  position: absolute;
  border-radius: 50%;
  filter: blur(90px);
  pointer-events: none;
}

.glow-a {
  width: 340px;
  height: 340px;
  right: -100px;
  top: 18%;
  background: rgba(59, 130, 246, 0.22);
}

.glow-b {
  width: 300px;
  height: 300px;
  left: 8%;
  bottom: -120px;
  background: rgba(124, 58, 237, 0.2);
}

.auth-panel {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 40px 32px;
  background: radial-gradient(600px 400px at 80% 0%, rgba(219, 234, 254, 0.5), transparent 70%), #f8fafc;
}

.mobile-brand {
  display: none;
  align-items: center;
  gap: 10px;
  width: 100%;
  max-width: 440px;
  margin-bottom: 22px;
}

.mobile-brand b {
  display: block;
  color: var(--ink-900);
  font-size: 15px;
}

.mobile-brand span {
  display: block;
  color: var(--ink-500);
  font-size: 11px;
}

.auth-card {
  width: 100%;
  max-width: 440px;
  padding: 34px 34px 26px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: 20px;
  box-shadow: 0 24px 60px rgba(15, 23, 42, 0.08);
}

.tab-switch {
  display: inline-flex;
  padding: 4px;
  border-radius: 10px;
  background: #f1f5f9;
  margin-bottom: 26px;
}

.tab-switch button {
  min-width: 82px;
  height: 34px;
  padding: 0 18px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--ink-500);
  font-size: 13.5px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.16s ease;
}

.tab-switch button.active {
  background: #fff;
  color: var(--ink-900);
  box-shadow: 0 1px 3px rgba(15, 23, 42, 0.1);
}

.card-head h2 {
  font-size: 24px;
  font-weight: 700;
  letter-spacing: -0.02em;
  color: var(--ink-900);
}

.card-head p {
  margin-top: 7px;
  color: var(--ink-500);
  font-size: 13px;
  line-height: 1.6;
}

.submit-btn {
  width: 100%;
  height: 44px;
  margin-top: 6px;
  border-radius: 10px;
  font-size: 14.5px;
  font-weight: 600;
}

:deep(.el-form-item) {
  margin-bottom: 18px;
}

:deep(.el-form-item__label) {
  color: var(--ink-700);
  font-size: 13px;
  font-weight: 500;
  padding-bottom: 6px;
}

:deep(.el-input__wrapper) {
  border-radius: 9px;
  box-shadow: 0 0 0 1px var(--line) inset;
}

:deep(.el-input__wrapper.is-focus) {
  box-shadow: 0 0 0 1px var(--brand-500) inset, 0 0 0 3px rgba(59, 130, 246, 0.1);
}

.demo-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 20px;
  padding: 12px 14px;
  border: 1px dashed #c7d2fe;
  border-radius: 10px;
  background: #f8faff;
}

.demo-info {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.demo-label {
  color: var(--ink-500);
  font-size: 11px;
}

.demo-value {
  color: var(--brand-700);
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 13px;
  font-weight: 600;
}

.switch-hint {
  margin-top: 20px;
  text-align: center;
  color: var(--ink-500);
  font-size: 13px;
}

.switch-hint button {
  border: none;
  background: transparent;
  color: var(--brand-600);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  padding: 0 2px;
}

.security-note {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  margin-top: 24px;
  padding-top: 18px;
  border-top: 1px solid var(--line-soft);
  color: var(--ink-400);
  font-size: 11.5px;
}

@media (max-width: 1024px) {
  .auth-page {
    grid-template-columns: minmax(0, 1fr) minmax(420px, 0.95fr);
  }
  .auth-brand {
    padding: 32px 36px 26px;
  }
  .brand-copy {
    font-size: 13.5px;
  }
}

@media (max-width: 900px) {
  .auth-page {
    grid-template-columns: 1fr;
  }
  .auth-brand {
    padding: 34px 24px 30px;
    min-height: 280px;
  }
  .brand-body {
    margin: 36px 0 0;
    padding: 0;
    max-width: none;
  }
  .brand-body h1 {
    font-size: 38px;
    margin-top: 16px;
  }
  .brand-copy,
  .feature-list,
  .brand-metrics,
  .brand-foot {
    display: none;
  }
  .auth-panel {
    justify-content: flex-start;
    padding: 0 18px 40px;
    margin-top: -22px;
    background: #f8fafc;
  }
  .mobile-brand {
    display: none;
  }
  .auth-card {
    padding: 26px 22px 22px;
    border-radius: 18px;
    box-shadow: 0 16px 40px rgba(15, 23, 42, 0.08);
  }
}
</style>
