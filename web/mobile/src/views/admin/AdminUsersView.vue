<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import {
  Button,
  Cell,
  CellGroup,
  Empty,
  Field,
  Icon,
  Loading,
  NavBar,
  Popup,
  PullRefresh,
  Tag,
  showConfirmDialog,
  showToast,
} from 'vant'
import { adminApi, type CreateUserPayload } from '@/api/admin'
import { walletApi, type WalletMutationPayload } from '@/api/wallets'
import type { Role, Tenant, UserInfo } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { formatCents, roleTagType, roleText } from '@/utils/format'
import { passwordStrengthError } from '@/utils/password'

const auth = useAuthStore()

const keyword = ref('')
const users = ref<UserInfo[]>([])
const tenants = ref<Tenant[]>([])
const loading = ref(true)
const refreshing = ref(false)

const createOpen = ref(false)
const creating = ref(false)
const tenantPopup = ref(false)
const createForm = reactive({
  phone: '',
  email: '',
  password: '',
  name: '',
  role: 'user',
  tenantId: '',
})

const editOpen = ref(false)
const editing = ref(false)
// 用户 ID 后端是 int64，必须用 number，否则 updateUser 请求体里的 id 是字符串，服务端返回 400。
const editForm = reactive({ id: 0, status: '', email: '', name: '' })

const rechargeOpen = ref(false)
const recharging = ref(false)
const rechargingUser = ref<UserInfo | null>(null)
const rechargeForm = reactive({
  amountCents: '',
  method: 'cash',
  voucherNo: '',
  remark: '',
})

async function load(): Promise<void> {
  loading.value = true
  try {
    const [userData, tenantData] = await Promise.all([
      adminApi.users(keyword.value.trim() || undefined),
      auth.role === 'super' ? adminApi.tenants() : Promise.resolve([]),
    ])
    users.value = userData || []
    tenants.value = tenantData || []
  } finally {
    loading.value = false
  }
}

const tenantNameOf = (id: number): string =>
  tenants.value.find((t) => t.id === id)?.name || '请选择租户'

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

function resetCreateForm(): void {
  createForm.phone = ''
  createForm.email = ''
  createForm.password = ''
  createForm.name = ''
  createForm.role = 'user'
  createForm.tenantId = ''
}

async function createUser(): Promise<void> {
  if (!createForm.phone.trim() || !createForm.password || !createForm.name.trim()) {
    showToast('请填写手机号、密码和姓名')
    return
  }
  // 口令强度：与后端规则一致，避免提交后才被 400 拒绝。
  const strengthMsg = passwordStrengthError(createForm.password)
  if (strengthMsg) {
    showToast(strengthMsg)
    return
  }

  const payload: CreateUserPayload = {
    phone: createForm.phone.trim(),
    email: createForm.email.trim(),
    password: createForm.password,
    name: createForm.name.trim(),
  }
  if (auth.role === 'super') {
    payload.role = createForm.role as Role
    // tenantId 必须是 number：后端 userReq.TenantID 是 int64，
    // 传字符串会让 decodeJSON 直接失败并返回 400。
    if (createForm.tenantId.trim()) payload.tenantId = Number(createForm.tenantId.trim())
  }

  creating.value = true
  try {
    await adminApi.createUser(payload)
    showToast({ type: 'success', message: '用户创建成功' })
    createOpen.value = false
    resetCreateForm()
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    creating.value = false
  }
}

function openEdit(user: UserInfo): void {
  editForm.id = user.id
  editForm.status = user.status || ''
  editForm.email = user.email || ''
  editForm.name = user.name || ''
  editOpen.value = true
}

async function saveUser(): Promise<void> {
  if (!editForm.status.trim()) {
    showToast('请填写用户状态')
    return
  }
  editing.value = true
  try {
    // 姓名与邮箱是 users 表的全局字段，只有平台超管能改。
    // 租户管理员提交这两个字段会被后端整单拒绝（403），这里按角色裁剪。
    const payload: { status: string; email?: string; name?: string } = {
      status: editForm.status.trim(),
    }
    if (auth.role === 'super') {
      payload.email = editForm.email.trim()
      payload.name = editForm.name.trim()
    }
    await adminApi.updateUser(editForm.id, payload)
    showToast({ type: 'success', message: '保存成功' })
    editOpen.value = false
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    editing.value = false
  }
}

function openRecharge(user: UserInfo): void {
  rechargingUser.value = user
  Object.assign(rechargeForm, { amountCents: '', method: 'cash', voucherNo: '', remark: '' })
  rechargeOpen.value = true
}

async function submitRecharge(): Promise<void> {
  const user = rechargingUser.value
  if (!user) return
  const amount = Number(rechargeForm.amountCents)
  if (!Number.isInteger(amount) || amount <= 0) {
    showToast('金额需为正整数（单位：分）')
    return
  }
  const MAX_AMOUNT_CENTS = 100_000_000
  if (amount > MAX_AMOUNT_CENTS) {
    showToast(`单次金额不能超过 ${MAX_AMOUNT_CENTS / 100} 元`)
    return
  }
  try {
    await showConfirmDialog({
      title: '充值确认',
      message: `确认为「${user.name || user.phone}」充值 ${(amount / 100).toFixed(2)} 元？`,
      confirmButtonText: '确认',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  recharging.value = true
  try {
    const payload: WalletMutationPayload = {
      userId: user.id,
      amountCents: amount,
      method: rechargeForm.method.trim() || 'cash',
      voucherNo: rechargeForm.voucherNo.trim(),
      remark: rechargeForm.remark.trim(),
    }
    if (auth.role === 'super' && user.tenantId) {
      payload.tenantId = Number(user.tenantId)
    }
    await walletApi.recharge(payload)
    showToast({ type: 'success', message: '充值成功' })
    rechargeOpen.value = false
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    recharging.value = false
  }
}

onMounted(load)

// 超管重置他人口令
const resetPwdOpen = ref(false)
const resettingPwd = ref(false)
const resetPwdUser = ref<UserInfo | null>(null)
const resetPwdForm = reactive({ newPassword: '', confirmPassword: '' })

function openResetPassword(user: UserInfo): void {
  resetPwdUser.value = user
  Object.assign(resetPwdForm, { newPassword: '', confirmPassword: '' })
  resetPwdOpen.value = true
}

async function submitResetPassword(): Promise<void> {
  const user = resetPwdUser.value
  if (!user) return
  if (resetPwdForm.newPassword.length < 6) {
    showToast('口令长度至少 6 位')
    return
  }
  // 口令强度：与后端规则一致（此前前端只查长度，后端规则更严）。
  const strengthMsg = passwordStrengthError(resetPwdForm.newPassword)
  if (strengthMsg) {
    showToast(strengthMsg)
    return
  }
  if (resetPwdForm.newPassword !== resetPwdForm.confirmPassword) {
    showToast('两次输入的口令不一致')
    return
  }
  resettingPwd.value = true
  try {
    await adminApi.resetPassword(user.id, resetPwdForm.newPassword)
    showToast({ type: 'success', message: '口令已重置' })
    resetPwdOpen.value = false
  } catch {
    // 统一由 request.ts 提示
  } finally {
    resettingPwd.value = false
  }
}
</script>

<template>
  <div class="page--plain">
    <NavBar title="用户管理">
      <template #right>
        <Icon name="plus" size="20" @click="createOpen = true" />
      </template>
    </NavBar>

    <div class="search-bar">
      <Field v-model="keyword" placeholder="搜索手机号 / 姓名" clearable />
      <Button size="small" type="primary" @click="load">查询</Button>
    </div>

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading">
        <Loading type="spinner" />
      </div>
      <Empty v-else-if="users.length === 0" image="search" description="暂无用户" />
      <CellGroup v-else inset>
        <Cell
          v-for="user in users"
          :key="user.id"
          :title="`${user.name || '未命名'} · ${user.phone || '--'}`"
        >
          <template #value>
            <div class="col user-value">
              <Tag :type="roleTagType(user.role)" size="medium">
                {{ roleText(user.role) }}
              </Tag>
              <span class="money">¥{{ formatCents(user.balanceCents) }}</span>
            </div>
          </template>
          <template #label>
            <div class="col user-label">
              <span>{{ user.email || '未填写邮箱' }}</span>
              <span v-if="user.status" class="muted">状态：{{ user.status }}</span>
            </div>
          </template>
          <template #right-icon>
            <div class="row-actions">
              <Button
                v-if="auth.canRefund && user.role === 'user'"
                size="mini"
                plain
                type="success"
                @click="openRecharge(user)"
              >
                充值
              </Button>
              <Button size="mini" plain type="primary" @click="openEdit(user)">编辑</Button>
              <Button
                v-if="auth.role === 'super' || auth.role === 'tenant_admin'"
                size="mini"
                plain
                type="warning"
                @click="openResetPassword(user)"
              >
                重置口令
              </Button>
            </div>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>

    <Popup v-model:show="createOpen" position="bottom" round>
      <div class="popup-title">新建用户</div>
      <div class="popup-form">
        <Field v-model="createForm.name" label="姓名" placeholder="请输入姓名" />
        <Field v-model="createForm.phone" label="手机号" placeholder="请输入手机号" />
        <Field v-model="createForm.email" label="邮箱" placeholder="请输入邮箱" />
        <Field v-model="createForm.password" label="密码" type="password" placeholder="请输入初始密码" />
        <template v-if="auth.role === 'super'">
          <Field v-model="createForm.role" label="角色" placeholder="user / tenant_admin / operator" />
          <Cell title="所属租户" :value="tenantNameOf(Number(createForm.tenantId) || 0)" is-link @click="tenantPopup = true" />
        </template>
      </div>
      <div class="form-actions">
        <Button block @click="createOpen = false">取消</Button>
        <Button block type="primary" :loading="creating" @click="createUser">创建</Button>
      </div>
    </Popup>

    <Popup v-model:show="tenantPopup" position="bottom" round>
      <div class="popup-title">选择租户</div>
      <Cell
        v-for="t in tenants"
        :key="t.id"
        clickable
        :title="t.name"
        @click="createForm.tenantId = String(t.id); tenantPopup = false"
      />
      <div class="popup-foot">
        <Button block type="primary" @click="tenantPopup = false">关闭</Button>
      </div>
    </Popup>

    <Popup v-model:show="editOpen" position="bottom" round>
      <div class="popup-title">编辑用户</div>
      <div class="popup-form">
        <Field v-model="editForm.name" label="姓名" placeholder="请输入姓名" />
        <Field v-model="editForm.email" label="邮箱" placeholder="请输入邮箱" />
        <Field v-model="editForm.status" label="状态" placeholder="如 active / disabled" />
      </div>
      <div class="form-actions">
        <Button block @click="editOpen = false">取消</Button>
        <Button block type="primary" :loading="editing" @click="saveUser">保存</Button>
      </div>
    </Popup>

    <Popup v-model:show="rechargeOpen" position="bottom" round>
      <div class="popup-title">线下充值</div>
      <div class="popup-form">
        <Field readonly label="用户" :model-value="rechargingUser ? `${rechargingUser.name} · ${rechargingUser.phone}` : ''" />
        <Field v-model="rechargeForm.amountCents" label="金额(分)" type="digit" placeholder="请输入整数分" />
        <Field v-model="rechargeForm.method" label="方式" placeholder="cash / wechat / alipay / bank" />
        <Field v-model="rechargeForm.voucherNo" label="凭证号" placeholder="选填" />
        <Field v-model="rechargeForm.remark" label="备注" placeholder="选填" />
      </div>
      <div class="form-actions">
        <Button block @click="rechargeOpen = false">取消</Button>
        <Button block type="primary" :loading="recharging" @click="submitRecharge">确认充值</Button>
      </div>
    </Popup>

    <Popup v-model:show="resetPwdOpen" position="bottom" round>
      <div class="popup-title">重置用户口令</div>
      <div class="popup-form">
        <Field readonly label="用户" :model-value="resetPwdUser ? `${resetPwdUser.name} · ${resetPwdUser.phone}` : ''" />
        <Field v-model="resetPwdForm.newPassword" label="新口令" type="password" placeholder="至少 6 位" />
        <Field v-model="resetPwdForm.confirmPassword" label="确认口令" type="password" placeholder="再次输入新口令" />
      </div>
      <div class="muted" style="padding: 0 16px 8px; font-size: 12px">
        重置后该用户在本租户的登录会话立即失效，需用新口令重新登录。
      </div>
      <div class="form-actions">
        <Button block @click="resetPwdOpen = false">取消</Button>
        <Button block type="primary" :loading="resettingPwd" @click="submitResetPassword">确定</Button>
      </div>
    </Popup>
  </div>
</template>

<style scoped>
.search-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 12px;
}

.search-bar :deep(.van-cell) {
  padding: 8px 12px;
  border-radius: 8px;
}

.user-value {
  align-items: flex-end;
  gap: 4px;
}

.user-label {
  align-items: flex-start;
}

.row-actions {
  display: flex;
  gap: 4px;
  align-items: center;
}

.popup-title {
  padding: 16px;
  font-size: 15px;
  font-weight: 600;
  text-align: center;
}

.popup-form {
  max-height: 55vh;
  overflow-y: auto;
}

.form-actions {
  padding-bottom: calc(16px + env(safe-area-inset-bottom));
}
</style>
