<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import { adminApi } from '../../api'
import { formatTimestamp, shortId } from '../../utils/format'

const router = useRouter()
const nodes = ref([])
const nodeId = ref(null)
const images = ref([])
const loading = ref(false)
const nodesLoading = ref(false)
const loadError = ref('')

const pullVisible = ref(false)
const pullLoading = ref(false)
const pullRef = ref(null)
const pullForm = reactive({ ref: '' })
const pullRules = {
  ref: [{ required: true, message: '请输入镜像地址', trigger: 'blur' }],
}
const suggestions = [
  'pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime',
  'nvidia/cuda:12.1.1-runtime-ubuntu22.04',
  'ubuntu:22.04',
]

const currentNode = computed(() => nodes.value.find((node) => node.id === nodeId.value) || null)
const hasNodes = computed(() => nodes.value.length > 0)

async function loadNodes() {
  nodesLoading.value = true
  try {
    const list = await adminApi.nodes()
    nodes.value = Array.isArray(list) ? list : []
    if (!nodeId.value && nodes.value.length) {
      nodeId.value = nodes.value[0].id
      await loadImages()
    }
  } catch (error) {
    // 拦截器统一提示
  } finally {
    nodesLoading.value = false
  }
}

async function loadImages() {
  if (!nodeId.value) {
    images.value = []
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    const list = await adminApi.images(nodeId.value)
    images.value = Array.isArray(list) ? list : []
  } catch (error) {
    loadError.value = error?.bizMessage || '镜像列表加载失败'
    images.value = []
  } finally {
    loading.value = false
  }
}

function tagText(row) {
  if (Array.isArray(row.repoTags) && row.repoTags.length) return row.repoTags.join(', ')
  return '未标记镜像'
}

function imageRef(row) {
  if (Array.isArray(row.repoTags) && row.repoTags.length) return row.repoTags[0]
  return row.id
}

function openPull() {
  if (!nodeId.value) {
    ElMessage.warning('请先选择节点')
    return
  }
  pullForm.ref = ''
  pullVisible.value = true
  nextTick(() => pullRef.value?.clearValidate())
}

function pickSuggestion(value) {
  pullForm.ref = value
}

async function submitPull() {
  const valid = await pullRef.value?.validate().catch(() => false)
  if (!valid) return
  pullLoading.value = true
  try {
    await adminApi.pullImage(nodeId.value, pullForm.ref.trim())
    ElMessage.success('镜像拉取任务已完成')
    pullVisible.value = false
    await loadImages()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    pullLoading.value = false
  }
}

async function removeImage(row) {
  const ref = imageRef(row)
  try {
    await ElMessageBox.confirm(
      '确定删除镜像「' + tagText(row) + '」吗？正在使用该镜像的容器可能无法正常运行。',
      '删除镜像',
      { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  try {
    await adminApi.removeImage(nodeId.value, ref, true)
    ElMessage.success('镜像已删除')
    await loadImages()
  } catch (error) {
    // 拦截器统一提示
  }
}

onMounted(loadNodes)
</script>

<template>
  <div class="page">
    <PageHeader title="镜像管理" subtitle="查看节点本地镜像，按需拉取或清理镜像。">
      <el-button :loading="loading" :disabled="!nodeId" @click="loadImages">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" :disabled="!nodeId" @click="openPull">拉取镜像</el-button>
    </PageHeader>

    <section class="surface panel">
      <div class="node-bar">
        <span class="node-bar-label">选择节点</span>
        <el-select
          v-model="nodeId"
          placeholder="请选择节点"
          class="node-select"
          :loading="nodesLoading"
          @change="loadImages"
        >
          <el-option
            v-for="node in nodes"
            :key="node.id"
            :label="node.name + ' · ' + (node.gpuModel || '未配置 GPU')"
            :value="node.id"
          />
        </el-select>
        <span v-if="currentNode" class="node-meta">
          {{ currentNode.host || currentNode.dockerApiUrl }} · {{ images.length }} 个镜像
        </span>
        <div class="spacer" />
        <el-button link type="primary" @click="router.push('/admin/nodes')">节点管理</el-button>
      </div>

      <div v-if="!hasNodes && !nodesLoading" class="empty-wrap">
        <el-empty description="还没有 GPU 节点，添加节点后即可管理镜像" :image-size="96">
          <el-button type="primary" @click="router.push('/admin/nodes')">添加节点</el-button>
        </el-empty>
      </div>

      <template v-else>
        <el-table v-loading="loading" :data="images" row-key="id">
          <el-table-column label="仓库标签" min-width="280">
            <template #default="{ row }">
              <div class="repo-tags">
                <el-tag v-for="tag in row.repoTags || []" :key="tag" size="small" effect="plain" class="repo-tag">
                  {{ tag }}
                </el-tag>
                <span v-if="!row.repoTags || !row.repoTags.length" class="muted">未标记镜像</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="镜像 ID" width="150">
            <template #default="{ row }">
              <span class="mono">{{ shortId(row.id) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="大小" width="110">
            <template #default="{ row }">{{ row.sizeText || '—' }}</template>
          </el-table-column>
          <el-table-column label="创建时间" width="180">
            <template #default="{ row }">{{ formatTimestamp(row.created) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="100" fixed="right">
            <template #default="{ row }">
              <el-button link type="danger" @click="removeImage(row)">删除</el-button>
            </template>
          </el-table-column>

          <template #empty>
            <div class="empty-wrap">
              <el-empty
                :description="loadError || '该节点暂无本地镜像，可以拉取一个运行时镜像' "
                :image-size="92"
              >
                <el-button v-if="loadError" @click="loadImages">重新加载</el-button>
                <el-button v-else type="primary" @click="openPull">拉取镜像</el-button>
              </el-empty>
            </div>
          </template>
        </el-table>
      </template>
    </section>

    <el-dialog v-model="pullVisible" title="拉取镜像" width="min(560px, 92vw)" destroy-on-close>
      <el-form ref="pullRef" :model="pullForm" :rules="pullRules" label-position="top">
        <el-form-item label="镜像地址" prop="ref">
          <el-input v-model="pullForm.ref" placeholder="例如 pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime" />
        </el-form-item>
      </el-form>
      <p class="suggest-label">常用镜像</p>
      <div class="suggest-list">
        <button v-for="item in suggestions" :key="item" type="button" @click="pickSuggestion(item)">
          {{ item }}
        </button>
      </div>
      <el-alert
        type="info"
        :closable="false"
        show-icon
        title="拉取耗时取决于镜像大小与节点网络"
        description="平台会等待 Docker 拉取完成，大镜像可能需要数分钟。"
      />
      <template #footer>
        <el-button @click="pullVisible = false">取消</el-button>
        <el-button type="primary" :loading="pullLoading" @click="submitPull">开始拉取</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.node-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
  padding-bottom: 16px;
  border-bottom: 1px solid var(--line-soft);
}
.node-bar-label {
  color: var(--ink-500);
  font-size: 12.5px;
}
.node-select {
  width: 290px;
}
.node-meta {
  color: var(--ink-400);
  font-size: 11.5px;
}
.repo-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}
.repo-tag {
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 11px;
}
.suggest-label {
  margin-bottom: 8px;
  color: var(--ink-500);
  font-size: 12px;
}
.suggest-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 16px;
}
.suggest-list button {
  padding: 8px 11px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: #f8fafc;
  color: var(--ink-600);
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 11.5px;
  text-align: left;
  cursor: pointer;
  word-break: break-all;
  transition: all 0.15s ease;
}
.suggest-list button:hover {
  border-color: #93c5fd;
  background: #eff6ff;
  color: var(--brand-700);
}
@media (max-width: 700px) {
  .node-select {
    width: 100%;
  }
}
</style>