<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">SMTP 邮件配置（按租户生效）</h2>
      <el-button type="primary" :loading="saving" @click="save">保存配置</el-button>
    </div>

    <el-alert
      v-if="!auth.canConfigSmtp"
      type="warning"
      :closable="false"
      show-icon
      title="当前角色无权修改 SMTP 配置"
      style="margin-bottom: 16px"
    />

    <el-alert
      type="info"
      :closable="false"
      show-icon
      title="每个租户使用自己的发件邮箱发送通知，只对该租户的场站、充电桩和用户生效。"
      style="margin-bottom: 16px"
    />

    <el-card shadow="never">
      <el-form ref="formRef" :model="form" :rules="rules" label-width="120px" style="max-width: 760px">
        <el-form-item v-if="auth.isSuper" label="配置租户">
          <el-select v-model="selectedTenantId" style="width: 100%" filterable placeholder="请选择租户" @change="load">
            <el-option v-for="t in tenants" :key="t.id" :label="t.name" :value="t.id" />
          </el-select>
        </el-form-item>

        <el-form-item label="发件邮箱" prop="email">
          <el-input
            v-model="form.email"
            placeholder="例如 123456@qq.com（租户自己的邮箱）"
            @change="applyPreset"
          />
        </el-form-item>

        <el-form-item label="邮箱密码" prop="password">
          <el-input
            v-model="form.password"
            type="password"
            show-password
            placeholder="一般是邮箱服务商提供的「授权码」，不是邮箱登录密码"
          />
        </el-form-item>

        <el-alert
          v-if="presetHint"
          type="success"
          :closable="false"
          show-icon
          :title="presetHint"
          style="margin-bottom: 16px"
        />

        <el-form-item label="启用邮件通知">
          <el-switch v-model="form.enabled" />
        </el-form-item>

        <el-collapse class="advanced">
          <el-collapse-item title="高级设置（SMTP 服务器参数，一般无需修改）" name="advanced">
            <el-form-item label="SMTP 主机" prop="host">
              <el-input v-model="form.host" placeholder="如 smtp.qq.com" />
            </el-form-item>
            <el-form-item label="端口" prop="port">
              <el-input-number v-model="form.port" :min="1" :max="65535" />
            </el-form-item>
            <el-form-item label="登录账号" prop="username">
              <el-input v-model="form.username" placeholder="默认为发件邮箱" />
            </el-form-item>
            <el-form-item label="发件地址" prop="from">
              <el-input v-model="form.from" placeholder="默认为发件邮箱" />
            </el-form-item>
            <el-form-item label="加密方式" prop="encryption">
              <el-select v-model="form.encryption" style="width: 100%">
                <el-option label="不加密" value="none" />
                <el-option label="SSL（465 端口常用）" value="ssl" />
                <el-option label="STARTTLS（587 端口常用）" value="starttls" />
              </el-select>
            </el-form-item>
            <div class="text-muted" style="font-size: 12px; line-height: 1.6">
              输入发件邮箱后会自动推断以上参数；若服务商比较特殊，可在此手动修改。
            </div>
          </el-collapse-item>
        </el-collapse>
      </el-form>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, type FormInstance, type FormRules } from 'element-plus'
import { smtpApi } from '@/api/smtp'
import { tenantsApi } from '@/api/tenants'
import { inferSmtpPreset } from '@/utils/smtp'
import { useAuthStore } from '@/stores/auth'

interface SmtpForm {
  email: string
  host: string
  port: number
  username: string
  password: string
  from: string
  encryption: 'none' | 'ssl' | 'starttls'
  enabled: boolean
}

const auth = useAuthStore()
const saving = ref(false)
const formRef = ref<FormInstance>()
const tenants = ref<{ id: number; name: string }[]>([])
const selectedTenantId = ref<number | null>(null)
const form = reactive<SmtpForm>({
  email: '',
  host: '',
  port: 465,
  username: '',
  password: '',
  from: '',
  encryption: 'ssl',
  enabled: false,
})

const rules: FormRules = {
  email: [
    { required: true, message: '请输入发件邮箱', trigger: 'blur' },
    { type: 'email', message: '邮箱格式不正确', trigger: 'blur' },
  ],
  password: [{ required: true, message: '请输入邮箱密码或授权码', trigger: 'blur' }],
}

const presetHint = computed(() => inferSmtpPreset(form.email).hint)

function applyPreset(): void {
  const preset = inferSmtpPreset(form.email)
  form.host = preset.host
  form.port = preset.port
  form.encryption = preset.encryption
  // 登录账号与发件地址默认等于发件邮箱，用户可在高级设置中覆盖。
  if (!form.username) form.username = form.email
  if (!form.from) form.from = form.email
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败'
}

async function load(): Promise<void> {
  const tenantId = auth.isSuper ? selectedTenantId.value || undefined : undefined
  if (auth.isSuper && !tenantId) {
    Object.assign(form, {
      email: '', host: '', port: 465, username: '', password: '', from: '',
      encryption: 'ssl', enabled: false,
    })
    return
  }
  try {
    const config = await smtpApi.get(tenantId)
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
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

onMounted(async () => {
  if (auth.isSuper) {
    try {
      tenants.value = await tenantsApi.list()
      if (tenants.value.length > 0) selectedTenantId.value = tenants.value[0].id
    } catch (error) {
      ElMessage.error(errorText(error))
    }
  }
  await load()
})

async function save(): Promise<void> {
  if (!auth.canConfigSmtp) {
    ElMessage.warning('当前角色无权修改 SMTP 配置')
    return
  }
  if (auth.isSuper && !selectedTenantId.value) {
    ElMessage.warning('请先选择要配置的租户')
    return
  }
  if (!formRef.value) return
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  const payload = {
    host: form.host || inferSmtpPreset(form.email).host,
    port: form.port || inferSmtpPreset(form.email).port,
    username: form.username || form.email,
    password: form.password,
    from: form.from || form.email,
    encryption: form.encryption || inferSmtpPreset(form.email).encryption,
    enabled: form.enabled,
  }
  saving.value = true
  try {
    await smtpApi.update(payload, auth.isSuper ? selectedTenantId.value || undefined : undefined)
    ElMessage.success('保存成功')
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.advanced {
  margin-top: 8px;
}
</style>
