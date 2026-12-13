import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import App from './App.vue'
import router from './router'
import { useAuthStore } from './store/auth'
import './styles/index.css'

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
app.use(router)
app.use(ElementPlus, { locale: zhCn })
app.mount('#app')

// 刷新后先用本地缓存的用户信息渲染，再向控制面静默刷新一次；401 由 axios 拦截器统一处理。
const auth = useAuthStore(pinia)
if (auth.token) {
  auth.fetchMe().catch(() => {})
}
