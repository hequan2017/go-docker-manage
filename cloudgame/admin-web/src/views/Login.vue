<script setup>
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import AppIcon from '../components/AppIcon.vue'
import { useAuthStore } from '../store/auth'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const formRef = ref(null)
const loading = ref(false)
const form = reactive({ username: '', password: '' })

const rules = {
  username: [{ required: true, message: '请输入管理员账号', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}

// 只接受站内路径，避免被 redirect 参数带到外部站点。
function targetPath() {
  const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : ''
  if (redirect.startsWith('/') && !redirect.startsWith('//') && !redirect.startsWith('/login')) {
    return redirect
  }
  return '/dashboard'
}

async function submit() {
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  loading.value = true
  try {
    await auth.login({ username: form.username.trim(), password: form.password })
    ElMessage.success('欢迎回来，' + auth.displayName)
    router.replace(targetPath())
  } catch (error) {
    // 接口层是 silent 的，这里统一提示（含非管理员账号的拦截提示）
    ElMessage.error(error.bizMessage || '登录失败，请稍后重试')
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <div class="glow glow-a" aria-hidden="true" />
    <div class="glow glow-b" aria-hidden="true" />

    <div class="login-card">
      <section class="showcase">
        <div class="brand">
          <div class="brand-mark">
            <AppIcon name="cloud" :size="24" />
          </div>
          <div>
            <b>云游戏控制台</b>
            <span>CloudGame Control</span>
          </div>
        </div>

        <div class="showcase-body">
          <p class="eyebrow">GAME STREAMING PLATFORM</p>
          <h1>运营管理后台</h1>
          <p class="lead">游戏库、节点、会话、用户与计费流水，一处管理整条云游戏业务链路。</p>

          <ul class="feature-list">
            <li><AppIcon name="games" :size="17" /><span>游戏上下架与定价维护</span></li>
            <li><AppIcon name="nodes" :size="17" /><span>节点健康检查与容量跟踪</span></li>
            <li><AppIcon name="sessions" :size="17" /><span>会话强杀与 agent 启动命令</span></li>
            <li><AppIcon name="billing" :size="17" /><span>按分钟计费流水与调账</span></li>
          </ul>
        </div>

        <div class="showcase-foot">
          <span class="dot" />
          <span>control :8090 · signaling :8443</span>
        </div>
      </section>

      <section class="form-side">
        <div class="form-head">
          <h2>管理员登录</h2>
          <p>该后台仅允许 role=admin 的账号访问</p>
        </div>

        <el-form ref="formRef" :model="form" :rules="rules" label-position="top" @submit.prevent="submit">
          <el-form-item label="账号" prop="username">
            <el-input
              v-model="form.username"
              size="large"
              placeholder="请输入管理员账号"
              autocomplete="username"
              clearable
            />
          </el-form-item>
          <el-form-item label="密码" prop="password">
            <el-input
              v-model="form.password"
              type="password"
              size="large"
              placeholder="请输入密码"
              autocomplete="current-password"
              show-password
              @keyup.enter="submit"
            />
          </el-form-item>
          <el-button type="primary" size="large" class="submit-btn" :loading="loading" @click="submit">
            {{ loading ? '登录中…' : '登 录' }}
          </el-button>
        </el-form>

        <div class="form-tip">
          <AppIcon name="key" :size="15" />
          <span>开发种子账号：<b>admin</b> / <b>admin123</b>（首次启动 control 时自动创建）</span>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.login-page {
  position: relative;
  min-height: 100vh;
  display: grid;
  place-items: center;
  padding: 32px 20px;
  overflow: hidden;
  background:
    radial-gradient(900px 500px at 10% 0%, rgba(37, 99, 235, 0.35), transparent 60%),
    radial-gradient(800px 500px at 95% 100%, rgba(124, 58, 237, 0.28), transparent 55%),
    #070d1a;
}

.glow {
  position: absolute;
  border-radius: 50%;
  filter: blur(10px);
  opacity: 0.5;
  pointer-events: none;
}

.glow-a {
  width: 320px;
  height: 320px;
  top: -120px;
  right: 18%;
  background: radial-gradient(circle, rgba(96, 165, 250, 0.35), transparent 70%);
}

.glow-b {
  width: 380px;
  height: 380px;
  bottom: -160px;
  left: 12%;
  background: radial-gradient(circle, rgba(167, 139, 250, 0.3), transparent 70%);
}

.login-card {
  position: relative;
  z-index: 1;
  display: grid;
  grid-template-columns: 1.05fr 0.95fr;
  width: min(980px, 100%);
  border-radius: 24px;
  overflow: hidden;
  background: #fff;
  box-shadow: 0 40px 100px rgba(2, 6, 23, 0.55);
}

.showcase {
  display: flex;
  flex-direction: column;
  gap: 26px;
  padding: 44px 42px;
  color: #e2e8f0;
  background:
    radial-gradient(600px 300px at 0% 0%, rgba(37, 99, 235, 0.4), transparent 60%),
    linear-gradient(160deg, #0b1220, #101a30 60%, #0b1220);
}

.brand {
  display: flex;
  align-items: center;
  gap: 12px;
}

.brand-mark {
  width: 42px;
  height: 42px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  color: #fff;
  background: linear-gradient(135deg, #3b82f6, #7c3aed);
  box-shadow: 0 8px 20px rgba(59, 130, 246, 0.35);
}

.brand b {
  display: block;
  color: #f8fafc;
  font-size: 15px;
  letter-spacing: 0.02em;
}

.brand span {
  display: block;
  margin-top: 2px;
  color: #64748b;
  font-size: 10px;
  letter-spacing: 0.16em;
  text-transform: uppercase;
}

.showcase-body {
  flex: 1;
}

.eyebrow {
  color: #60a5fa;
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.2em;
}

.showcase-body h1 {
  margin-top: 12px;
  color: #fff;
  font-size: 32px;
  line-height: 1.25;
  letter-spacing: -0.02em;
}

.lead {
  margin-top: 12px;
  max-width: 360px;
  color: #94a3b8;
  font-size: 13.5px;
  line-height: 1.75;
}

.feature-list {
  margin: 30px 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.feature-list li {
  display: flex;
  align-items: center;
  gap: 11px;
  color: #cbd5e1;
  font-size: 13px;
}

.feature-list .app-icon {
  width: 30px;
  height: 30px;
  padding: 6px;
  border-radius: 9px;
  color: #93c5fd;
  background: rgba(59, 130, 246, 0.14);
  border: 1px solid rgba(96, 165, 250, 0.18);
  box-sizing: border-box;
}

.showcase-foot {
  display: flex;
  align-items: center;
  gap: 8px;
  color: #475569;
  font-size: 11px;
}

.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 3px rgba(34, 197, 94, 0.14);
}

.form-side {
  display: flex;
  flex-direction: column;
  justify-content: center;
  padding: 48px 46px;
}

.form-head h2 {
  font-size: 23px;
  color: var(--ink-900);
  letter-spacing: -0.02em;
}

.form-head p {
  margin-top: 8px;
  margin-bottom: 26px;
  color: var(--ink-500);
  font-size: 12.5px;
}

.submit-btn {
  width: 100%;
  margin-top: 6px;
  height: 44px;
  font-size: 15px;
  letter-spacing: 0.1em;
  border-radius: 10px;
}

.form-tip {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin-top: 24px;
  padding: 11px 13px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px dashed #e2e8f0;
  color: var(--ink-500);
  font-size: 12px;
  line-height: 1.65;
}

.form-tip .app-icon {
  margin-top: 2px;
  color: var(--ink-400);
}

.form-tip b {
  color: var(--ink-700);
  font-family: 'SFMono-Regular', Consolas, monospace;
}

@media (max-width: 860px) {
  .login-card {
    grid-template-columns: 1fr;
    max-width: 440px;
  }
  .showcase {
    padding: 30px 30px 26px;
    gap: 18px;
  }
  .showcase-body h1 {
    font-size: 26px;
  }
  .lead,
  .feature-list {
    display: none;
  }
  .form-side {
    padding: 32px 28px 34px;
  }
}
</style>
