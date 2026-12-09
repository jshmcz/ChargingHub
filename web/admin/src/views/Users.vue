<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">用户管理</h2>
      <el-button type="primary" @click="openCreate">新建用户</el-button>
    </div>

    <div class="table-toolbar">
      <el-input
        v-model="keyword"
        placeholder="按手机号 / 邮箱 / 姓名搜索"
        clearable
        style="width: 260px"
        @keyup.enter="load"
      />
      <el-button @click="load">搜索</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="820">
        <el-table-column prop="name" label="姓名" min-width="120" />
        <el-table-column prop="phone" label="手机号" min-width="140" />
        <el-table-column prop="email" label="邮箱" min-width="180" />
        <el-table-column v-if="auth.isSuper" prop="tenantName" label="所属租户" min-width="140" />
        <el-table-column label="角色" width="130">
          <template #default="{ row }">
            <el-tag :type="roleTagType(row.role)">{{ roleText(row.role) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="钱包余额" width="130">
          <template #default="{ row }">{{ formatCents(row.balanceCents) }}</template>
        </el-table-column>
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <el-tag :type="row.status === 'disabled' ? 'danger' : 'success'">
              {{ statusText(row.status) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="320" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="auth.canRecharge && row.role === 'user'"
              link
              type="success"
              @click="openRecharge(row)"
            >
              充值
            </el-button>
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
            <el-button
              v-if="auth.isSuper || auth.isTenantAdmin"
              link
              type="warning"
              @click="openResetPassword(row)"
            >
              重置口令
            </el-button>
            <el-button
              v-if="row.status !== 'disabled'"
              link
              type="danger"
              @click="disableUser(row)"
            >
              禁用
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <div class="pagination-wrapper">
      <el-pagination
        background
        layout="total, prev, pager, next"
        :total="list.length"
        v-model:current-page="page"
        :page-size="pageSize"
      />
    </div>

    <el-dialog v-model="createVisible" title="新建用户" width="480px">
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="90px">
        <el-form-item label="姓名" prop="name">
          <el-input v-model="createForm.name" />
        </el-form-item>
        <el-form-item label="手机号" prop="phone">
          <el-input v-model="createForm.phone" />
        </el-form-item>
        <el-form-item label="邮箱" prop="email">
          <el-input v-model="createForm.email" />
        </el-form-item>
        <el-form-item label="密码" prop="password">
          <el-input v-model="createForm.password" type="password" show-password />
        </el-form-item>
        <template v-if="auth.isSuper">
          <el-form-item label="角色" prop="role">
            <el-select v-model="createForm.role" style="width: 100%">
              <el-option label="租户管理员" value="tenant_admin" />
              <el-option label="充电用户" value="user" />
            </el-select>
          </el-form-item>
          <el-form-item label="所属租户" prop="tenantId">
            <el-select v-model="createForm.tenantId" style="width: 100%" filterable placeholder="选择租户">
              <el-option v-for="t in tenants" :key="t.id" :label="t.name" :value="String(t.id)" />
            </el-select>
          </el-form-item>
        </template>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="createVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="create">确定</el-button>
        </div>
      </template>
    </el-dialog>

    <el-dialog v-model="editVisible" title="编辑用户" width="460px">
      <el-form ref="editFormRef" :model="editForm" :rules="editRules" label-width="80px">
        <el-form-item label="姓名" prop="name">
          <el-input v-model="editForm.name" />
        </el-form-item>
        <el-form-item label="邮箱" prop="email">
          <el-input v-model="editForm.email" />
        </el-form-item>
        <el-form-item label="状态" prop="status">
          <el-select v-model="editForm.status" style="width: 100%">
            <el-option label="启用" value="active" />
            <el-option label="停用" value="disabled" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="editVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="update">保存</el-button>
        </div>
      </template>
    </el-dialog>

    <el-dialog v-model="resetPwdVisible" title="重置用户口令" width="440px">
      <el-form ref="resetPwdFormRef" :model="resetPwdForm" :rules="resetPwdRules" label-width="90px">
        <el-form-item label="用户">
          <span>{{ resetPwdUserName }}</span>
        </el-form-item>
        <el-form-item label="新口令" prop="newPassword">
          <el-input v-model="resetPwdForm.newPassword" type="password" show-password />
        </el-form-item>
        <el-form-item label="确认口令" prop="confirmPassword">
          <el-input v-model="resetPwdForm.confirmPassword" type="password" show-password />
        </el-form-item>
      </el-form>
      <div class="text-muted" style="font-size: 12px">
        重置后该用户在本租户的登录会话立即失效，需用新口令重新登录。
      </div>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="resetPwdVisible = false">取消</el-button>
          <el-button type="primary" :loading="resetPwdSaving" @click="submitResetPassword">确定</el-button>
        </div>
      </template>
    </el-dialog>

    <el-dialog v-model="rechargeVisible" title="线下充值" width="480px">
      <el-form ref="rechargeFormRef" :model="rechargeForm" :rules="rechargeRules" label-width="90px">
        <el-form-item label="用户">
          <span>{{ rechargeUserName }}</span>
        </el-form-item>
        <el-form-item label="金额(元)" prop="amountYuan">
          <el-input-number v-model="rechargeForm.amountYuan" :min="0.01" :precision="2" style="width: 100%" />
        </el-form-item>
        <el-form-item label="方式" prop="method">
          <el-select v-model="rechargeForm.method" style="width: 100%">
            <el-option label="现金" value="cash" />
            <el-option label="银行转账" value="bank" />
            <el-option label="微信" value="wechat" />
            <el-option label="支付宝" value="alipay" />
            <el-option label="其他" value="other" />
          </el-select>
        </el-form-item>
        <el-form-item label="凭证号">
          <el-input v-model="rechargeForm.voucherNo" placeholder="选填" />
        </el-form-item>
        <el-form-item label="备注">
          <el-input v-model="rechargeForm.remark" type="textarea" :rows="2" placeholder="选填" />
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="rechargeVisible = false">取消</el-button>
          <el-button type="primary" :loading="rechargeSaving" @click="submitRecharge">确定充值</el-button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { usersApi } from '@/api/users'
import { tenantsApi } from '@/api/tenants'
import { walletsApi } from '@/api/wallets'
import { ApiError } from '@/api/request'
import type { CreateUserPayload } from '@/api/users'
import type { WalletOpPayload } from '@/api/wallets'
import type { Role, User } from '@/api/types'
import { formatCents, roleTagType, roleText, yuanToCents } from '@/utils/format'
import { passwordStrengthError } from '@/utils/password'
import { useAuthStore } from '@/stores/auth'
import { errorText } from '@/utils/error'

const auth = useAuthStore()
const loading = ref(false)
const keyword = ref('')
const list = ref<User[]>([])
const tenants = ref<{ id: number; name: string }[]>([])
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)


async function load() {
  loading.value = true
  try {
    list.value = await usersApi.list(keyword.value || undefined)
    page.value = 1
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  if (auth.isSuper) {
    tenantsApi.list().then((rows) => { tenants.value = rows }).catch((e) => ElMessage.error('租户列表加载失败：' + errorText(e)))
  }
})

const saving = ref(false)
const createVisible = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive({
  name: '',
  phone: '',
  email: '',
  password: '',
  role: 'tenant_admin' as Role,
  tenantId: '',
})

const createRules: FormRules = {
  name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  phone: [{ required: true, message: '请输入手机号', trigger: 'blur' }],
  email: [{ required: true, type: 'email', message: '请输入正确邮箱', trigger: 'blur' }],
  password: [
    { required: true, message: '请输入密码', trigger: 'blur' },
    {
      // 口令强度：与后端规则一致，避免用户填完整个表单才被 400 拒绝。
      validator: (_rule, value, callback) => {
        const msg = passwordStrengthError(String(value ?? ''))
        callback(msg ? new Error(msg) : undefined)
      },
      trigger: 'blur',
    },
  ],
  tenantId: [
    {
      validator: (_rule, value, callback) => {
        if (auth.isSuper && !value) callback(new Error('超管创建用户时需填写租户ID'))
        else callback()
      },
      trigger: 'blur',
    },
  ],
}

function openCreate() {
  Object.assign(createForm, {
    name: '',
    phone: '',
    email: '',
    password: '',
    role: 'tenant_admin' as Role,
    tenantId: '',
  })
  createVisible.value = true
}

function buildCreatePayload(confirmPhone?: string): CreateUserPayload {
  const payload: CreateUserPayload = {
    name: createForm.name,
    phone: createForm.phone,
    email: createForm.email,
    password: createForm.password,
  }
  if (auth.isSuper) {
    payload.role = createForm.role
    payload.tenantId = Number(createForm.tenantId)
  }
  if (confirmPhone) payload.confirmPhone = confirmPhone
  return payload
}

async function create() {
  if (!createFormRef.value) return
  try {
    await createFormRef.value.validate()
  } catch {
    return
  }
  saving.value = true
  try {
    await usersApi.create(buildCreatePayload())
    ElMessage.success('创建成功')
    createVisible.value = false
    await load()
  } catch (error) {
    // 该手机号已在其他租户存在：要求完整输入一次手机号确认。
    if (error instanceof ApiError && error.code === 409 && error.message.includes('其他租户')) {
      try {
        const answer = await ElMessageBox.prompt(
          `该手机号 ${createForm.phone} 已在其他租户存在。请完整输入该手机号以确认创建到本租户：`,
          '跨租户确认',
          {
            inputPlaceholder: '请输入完整手机号',
            confirmButtonText: '确认创建',
            cancelButtonText: '取消',
            inputValidator: (v: string) => v.trim() === createForm.phone.trim() || `请输入完整手机号 ${createForm.phone}`,
          },
        )
        await usersApi.create(buildCreatePayload(answer.value.trim()))
        ElMessage.success('创建成功')
        createVisible.value = false
        await load()
      } catch (confirmError) {
        if (confirmError !== 'cancel' && confirmError !== 'close') {
          ElMessage.error(errorText(confirmError))
        }
      }
    } else {
      ElMessage.error(errorText(error))
    }
  } finally {
    saving.value = false
  }
}

const editVisible = ref(false)
const editing = ref<User | null>(null)
const editFormRef = ref<FormInstance>()
const editForm = reactive({ name: '', email: '', status: 'active' })

const editRules: FormRules = {
  name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  email: [{ required: true, type: 'email', message: '请输入正确邮箱', trigger: 'blur' }],
}

function openEdit(row: User) {
  editing.value = row
  Object.assign(editForm, { name: row.name, email: row.email, status: row.status || 'active' })
  editVisible.value = true
}

async function update() {
  if (!editFormRef.value || !editing.value) return
  try {
    await editFormRef.value.validate()
  } catch {
    return
  }
  saving.value = true
  try {
    // 姓名与邮箱是 users 表的全局字段，被所有租户共享。
    // 后端只允许平台超管修改这两个字段（否则「租户 A 停用用户 → 该用户在租户 B 也无法登录」）。
    // 租户管理员提交这两个字段会被整单拒绝（403），所以这里按角色裁剪 payload。
    const payload: { name?: string; email?: string; status: string } = { status: editForm.status }
    if (auth.isSuper) {
      payload.name = editForm.name
      payload.email = editForm.email
    }
    await usersApi.update(editing.value.id, payload)
    ElMessage.success('保存成功')
    editVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    saving.value = false
  }
}

async function disableUser(row: User) {
  try {
    await ElMessageBox.confirm(`确认禁用用户「${row.name}」？`, '提示', { type: 'warning' })
  } catch {
    return
  }
  try {
    // 同上：禁用只改状态，不回传全局字段（否则非超管必得 403）。
    await usersApi.update(row.id, auth.isSuper
      ? { name: row.name, email: row.email, status: 'disabled' }
      : { status: 'disabled' })
    ElMessage.success('已禁用')
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

// 超管重置他人口令
const resetPwdVisible = ref(false)
const resetPwdSaving = ref(false)
const resetPwdFormRef = ref<FormInstance>()
const resetPwdTarget = ref<User | null>(null)
const resetPwdForm = reactive({ newPassword: '', confirmPassword: '' })

const resetPwdRules: FormRules = {
  newPassword: [
    { required: true, message: '请输入新口令', trigger: 'blur' },
    {
      // 口令强度：与后端规则一致（此前前端只写「至少 6 位」，
      // 后端早已收紧，规则不一致会让用户提交后才被拒）。
      validator: (_rule, value, callback) => {
        const msg = passwordStrengthError(String(value ?? ''))
        callback(msg ? new Error(msg) : undefined)
      },
      trigger: 'blur',
    },
  ],
  confirmPassword: [
    { required: true, message: '请再次输入新口令', trigger: 'blur' },
    {
      validator: (_rule, value: string, callback: (error?: Error) => void) => {
        if (value !== resetPwdForm.newPassword) callback(new Error('两次输入的口令不一致'))
        else callback()
      },
      trigger: 'blur',
    },
  ],
}

const resetPwdUserName = computed(() =>
  resetPwdTarget.value ? `${resetPwdTarget.value.name}（${resetPwdTarget.value.phone}）` : '',
)

function openResetPassword(row: User) {
  resetPwdTarget.value = row
  Object.assign(resetPwdForm, { newPassword: '', confirmPassword: '' })
  resetPwdVisible.value = true
}

async function submitResetPassword() {
  if (!resetPwdFormRef.value || !resetPwdTarget.value) return
  try {
    await resetPwdFormRef.value.validate()
  } catch {
    return
  }
  resetPwdSaving.value = true
  try {
    await usersApi.resetPassword(resetPwdTarget.value.id, resetPwdForm.newPassword)
    ElMessage.success('口令已重置')
    resetPwdVisible.value = false
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    resetPwdSaving.value = false
  }
}

const rechargeVisible = ref(false)
const rechargeSaving = ref(false)
const rechargeFormRef = ref<FormInstance>()
const rechargingUser = ref<User | null>(null)
const rechargeForm = reactive({
  amountYuan: 0,
  method: 'cash',
  voucherNo: '',
  remark: '',
})

const MAX_AMOUNT_YUAN = 1_000_000

const rechargeRules: FormRules = {
  amountYuan: [
    { required: true, message: '请输入充值金额', trigger: 'blur' },
    {
      validator: (_rule, value: number, callback: (e?: Error) => void) => {
        if (value > MAX_AMOUNT_YUAN) callback(new Error(`单次金额不能超过 ${MAX_AMOUNT_YUAN} 元`))
        else callback()
      },
      trigger: 'blur',
    },
  ],
}

const rechargeUserName = computed(() =>
  rechargingUser.value ? `${rechargingUser.value.name}（${rechargingUser.value.phone}）` : '',
)

function openRecharge(row: User) {
  rechargingUser.value = row
  Object.assign(rechargeForm, { amountYuan: 0, method: 'cash', voucherNo: '', remark: '' })
  rechargeVisible.value = true
}

async function submitRecharge() {
  if (!rechargingUser.value || !rechargeFormRef.value) return
  try {
    await rechargeFormRef.value.validate()
  } catch {
    return
  }
  try {
    await ElMessageBox.confirm(
      `确认为「${rechargeUserName.value}」充值 ¥${rechargeForm.amountYuan}？`,
      '充值确认',
      { type: 'warning' },
    )
  } catch {
    return
  }
  const payload: WalletOpPayload = {
    userId: rechargingUser.value.id,
    amountCents: yuanToCents(rechargeForm.amountYuan),
    method: rechargeForm.method,
    voucherNo: rechargeForm.voucherNo,
    remark: rechargeForm.remark,
  }
  if (auth.isSuper && rechargingUser.value.tenantId) {
    payload.tenantId = Number(rechargingUser.value.tenantId)
  }
  rechargeSaving.value = true
  try {
    await walletsApi.recharge(payload)
    ElMessage.success('充值成功')
    rechargeVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    rechargeSaving.value = false
  }
}

function statusText(status?: string): string {
  if (status === 'disabled') return '停用'
  return '启用'
}
</script>
