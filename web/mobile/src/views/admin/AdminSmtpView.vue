<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import {
  Button,
  Cell,
  CellGroup,
  Field,
  NavBar,
  Popup,
  Radio,
  RadioGroup,
  Switch,
  Tag,
  showToast,
} from 'vant'
import { adminApi } from '@/api/admin'
import type { SmtpConfig, Tenant } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { inferSmtpPreset } from '@/utils/smtp'

const auth = useAuthStore()

const loading = ref(false)
const saving = ref(false)
const tenants = ref<Tenant[]>([])
// 租户 ID 后端是 int64，必须用 number。
const selectedTenantId = ref<number>(0)
const tenantPopup = ref(false)
const advancedOpen = ref(false)

const form = reactive({
  email: '',
  host: '',
  port: 465,
  username: '',
  password: '',
  from: '',
  encryption: 'ssl' as SmtpConfig['encryption'],
  enabled: false,
})

const selectedTenantName = computed(
  () => tenants.value.find((t) => t.id === selectedTenantId.value)?.name || '请选择租户',
)
const presetHint = computed(() => inferSmtpPreset(form.email).hint)

const encryptionOptions: { value: SmtpConfig['encryption']; label: string }[] = [
  { value: 'none', label: '不加密' },
  { value: 'ssl', label: 'SSL（465）' },
  { value: 'starttls', label: 'STARTTLS（587）' },
]
function encryptionText(value: SmtpConfig['encryption']): string {
  return encryptionOptions.find((o) => o.value === value)?.label || value
}

function applyPreset(): void {
  const preset = inferSmtpPreset(form.email)
  form.host = preset.host
  form.port = preset.port
  form.encryption = preset.encryption
  if (!form.username) form.username = form.email
  if (!form.from) form.from = form.email
}

function resetForm(): void {
  Object.assign(form, {
    email: '',
    host: '',
    port: 465,
    username: '',
    password: '',
    from: '',
    encryption: 'ssl' as SmtpConfig['encryption'],
    enabled: false,
  })
}

function onTenantChange(): void {
  tenantPopup.value = false
  void load()
}

async function load(): Promise<void> {
  if (auth.isSuper && !selectedTenantId.value) {
    resetForm()
    return
  }
  loading.value = true
  try {
    const config = await adminApi.smtp(auth.isSuper ? selectedTenantId.value : undefined)
    if (config) {
      const email = config.from || config.username || ''
      Object.assign(form, {
        email,
        host: config.host || '',
        port: config.port || 465,
        username: config.username || email,
        password: config.password || '',
        from: config.from || email,
        encryption: config.encryption || 'ssl',
        enabled: config.enabled || false,
      })
    }
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  if (!auth.canConfigSmtp) {
    showToast('当前角色无权修改 SMTP 配置')
    return
  }
  if (auth.isSuper && !selectedTenantId.value) {
    showToast('请先选择要配置的租户')
    return
  }
  if (!form.email.trim()) {
    showToast('请填写发件邮箱')
    return
  }
  if (!form.password) {
    showToast('请填写邮箱密码或授权码')
    return
  }

  const preset = inferSmtpPreset(form.email)
  const payload: SmtpConfig = {
    host: form.host || preset.host,
    port: form.port || preset.port,
    username: form.username || form.email,
    password: form.password,
    from: form.from || form.email,
    encryption: form.encryption || preset.encryption,
    enabled: form.enabled,
  }
  saving.value = true
  try {
    await adminApi.updateSmtp(payload, auth.isSuper ? selectedTenantId.value : undefined)
    showToast({ type: 'success', message: '保存成功' })
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  if (auth.isSuper) {
    try {
      tenants.value = await adminApi.tenants()
      if (tenants.value.length > 0) selectedTenantId.value = tenants.value[0].id
    } catch {
      // 租户列表加载失败不阻塞表单
    }
  }
  await load()
})
</script>

<template>
  <div class="page--plain">
    <NavBar title="SMTP 邮件配置">
      <template #right>
        <Button v-if="auth.canConfigSmtp" size="small" type="primary" :loading="saving" @click="save">
          保存
        </Button>
      </template>
    </NavBar>

    <div v-if="loading" class="page-loading">加载中…</div>

    <template v-else>
      <div class="card card--pad smtp-intro">
        <p class="muted">每个租户使用自己的发件邮箱发送通知，只对该租户的场站、充电桩和用户生效。</p>
      </div>

      <CellGroup inset>
        <Cell
          v-if="auth.isSuper"
          title="配置租户"
          :value="selectedTenantName"
          is-link
          @click="tenantPopup = true"
        />
        <Field
          v-model="form.email"
          label="发件邮箱"
          placeholder="例如 123456@qq.com"
          @blur="applyPreset"
        />
        <Field
          v-model="form.password"
          label="邮箱密码"
          type="password"
          placeholder="一般是邮箱服务商提供的授权码"
        />
        <Cell title="启用邮件通知">
          <template #right-icon>
            <Switch v-model="form.enabled" />
          </template>
        </Cell>
      </CellGroup>

      <div v-if="presetHint" class="card card--pad hint-card">
        <span class="hint-tag">提示</span>
        <span class="hint-text">{{ presetHint }}</span>
      </div>

      <div class="card card--pad advanced-card">
        <div class="advanced-head" @click="advancedOpen = !advancedOpen">
          <span>高级设置（SMTP 服务器参数）</span>
          <span class="muted">{{ advancedOpen ? '收起 ▲' : '展开 ▼' }}</span>
        </div>
        <template v-if="advancedOpen">
          <div class="muted advanced-note">输入发件邮箱后会自动推断参数；服务商特殊时可在此手动修改。</div>
          <Field v-model="form.host" label="SMTP 主机" placeholder="如 smtp.qq.com" />
          <Field v-model="form.port" label="端口" type="number" placeholder="465 或 587" />
          <Field v-model="form.username" label="登录账号" placeholder="默认为发件邮箱" />
          <Field v-model="form.from" label="发件地址" placeholder="默认为发件邮箱" />
          <Cell title="加密方式">
            <template #value>
              <span class="muted">{{ encryptionText(form.encryption) }}</span>
            </template>
          </Cell>
          <div class="encrypt-choices">
            <Tag
              v-for="opt in encryptionOptions"
              :key="opt.value"
              :type="form.encryption === opt.value ? 'primary' : 'default'"
              class="encrypt-tag"
              @click="form.encryption = opt.value"
            >
              {{ opt.label }}
            </Tag>
          </div>
        </template>
      </div>
    </template>

    <Popup v-model:show="tenantPopup" position="bottom" round>
      <div class="popup-title">选择租户</div>
      <RadioGroup v-model="selectedTenantId" class="picker-list" @change="onTenantChange">
        <Cell v-for="tenant in tenants" :key="tenant.id" clickable @click="onTenantChange">
          <template #title>
            <Radio :name="tenant.id">{{ tenant.name }}</Radio>
          </template>
        </Cell>
      </RadioGroup>
      <div class="popup-foot">
        <Button block type="primary" @click="tenantPopup = false">关闭</Button>
      </div>
    </Popup>
  </div>
</template>

<style scoped>
.page-loading {
  padding: 40px;
  text-align: center;
  color: var(--ch-muted, #969799);
}

.smtp-intro {
  margin-bottom: 12px;
}

.smtp-intro p {
  margin: 0;
  line-height: 1.6;
  font-size: 13px;
}

.hint-card {
  margin-top: 12px;
  font-size: 13px;
  line-height: 1.6;
}

.hint-tag {
  display: inline-block;
  padding: 1px 6px;
  margin-right: 6px;
  border-radius: 4px;
  background: var(--ch-primary, #1989fa);
  color: #fff;
  font-size: 12px;
}

.advanced-card {
  margin-top: 12px;
}

.advanced-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-weight: 600;
  cursor: pointer;
}

.advanced-note {
  margin: 10px 0;
  font-size: 12px;
  line-height: 1.5;
}

.encrypt-choices {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  padding: 10px 0 2px;
}

.popup-title {
  padding: 16px;
  font-size: 15px;
  font-weight: 600;
  text-align: center;
}

.picker-list {
  max-height: 55vh;
  overflow-y: auto;
}

.popup-foot {
  padding: 12px 16px calc(12px + env(safe-area-inset-bottom));
}
</style>
