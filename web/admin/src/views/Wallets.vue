<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">{{ auth.isEndUser ? '我的钱包' : '钱包管理' }}</h2>
    </div>

    <div v-if="!auth.isEndUser" class="table-toolbar">
      <span class="text-muted">按用户筛选</span>
      <el-input
        v-model="keywordFilter"
        placeholder="输入用户姓名或手机号模糊查询"
        clearable
        style="width: 260px"
        @keyup.enter="load"
        @clear="load"
      />
      <el-button @click="load">查询</el-button>
      <el-button @click="keywordFilter = ''; load()">全部</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="760">
        <el-table-column prop="tenantName" label="所属租户" min-width="150" />
        <el-table-column prop="name" label="用户姓名" min-width="130" />
        <el-table-column prop="phone" label="手机号" min-width="150" />
        <el-table-column label="余额" min-width="140">
          <template #default="{ row }">{{ formatCents(row.balanceCents) }}</template>
        </el-table-column>
        <el-table-column label="预扣冻结" min-width="120">
          <template #default="{ row }">
            <span v-if="(row.frozenCents ?? 0) > 0" class="frozen-amount">
              {{ formatCents(row.frozenCents ?? 0) }}
            </span>
            <span v-else>-</span>
          </template>
        </el-table-column>
        <el-table-column label="可用余额" min-width="130">
          <template #default="{ row }">
            {{ formatCents(row.availableCents ?? row.balanceCents) }}
          </template>
        </el-table-column>
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <el-tag :type="row.status === 'frozen' ? 'danger' : 'success'">
              {{ row.status === 'frozen' ? '冻结' : '正常' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column v-if="!auth.isEndUser" label="操作" width="240" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="auth.canRecharge"
              link
              type="primary"
              @click="openOp('recharge', row)"
            >
              线下充值
            </el-button>
            <el-button
              v-if="auth.canRefund"
              link
              type="warning"
              @click="openOp('refund', row)"
            >
              线下退款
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

    <el-dialog v-model="dialogVisible" :title="opType === 'recharge' ? '线下充值' : '线下退款'" width="480px">
      <el-alert
        v-if="opType === 'refund'"
        type="warning"
        :closable="false"
        show-icon
        title="退款前请确认：余额充足，且用户无充电中/待结算订单、无待处理/生效中预约。"
        style="margin-bottom: 16px"
      />
      <el-form ref="formRef" :model="form" :rules="rules" label-width="90px">
        <el-form-item v-if="auth.isSuper" label="租户">
          <el-select v-model="form.tenantId" style="width: 100%" filterable placeholder="请选择租户">
            <el-option v-for="t in tenants" :key="t.id" :label="t.name" :value="t.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="用户">
          <span class="user-display">{{ opUserLabel }}</span>
        </el-form-item>
        <el-form-item label="金额(元)" prop="amountYuan">
          <el-input-number
            v-model="form.amountYuan"
            :min="0.01"
            :max="MAX_AMOUNT_YUAN"
            :precision="2"
            style="width: 100%"
          />
        </el-form-item>
        <el-form-item label="方式" prop="method">
          <el-select v-model="form.method" style="width: 100%">
            <el-option label="现金" value="cash" />
            <el-option label="银行转账" value="bank" />
            <el-option label="微信" value="wechat" />
            <el-option label="支付宝" value="alipay" />
            <el-option label="其他" value="other" />
          </el-select>
        </el-form-item>
        <el-form-item label="凭证号" prop="voucherNo">
          <el-input v-model="form.voucherNo" placeholder="选填" />
        </el-form-item>
        <el-form-item label="备注" prop="remark">
          <el-input v-model="form.remark" type="textarea" :rows="2" placeholder="选填" />
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="dialogVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="submit">确定</el-button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { walletsApi } from '@/api/wallets'
import { tenantsApi } from '@/api/tenants'
import type { WalletOpPayload } from '@/api/wallets'
import type { Wallet } from '@/api/types'
import { formatCents, yuanToCents } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'
import { errorText } from '@/utils/error'

const auth = useAuthStore()
const loading = ref(false)
const list = ref<Wallet[]>([])
const tenants = ref<{ id: number; name: string }[]>([])
const keywordFilter = ref('')
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)


async function load() {
  loading.value = true
  try {
    if (auth.isEndUser) {
      list.value = await walletsApi.myList()
    } else {
      list.value = await walletsApi.list(keywordFilter.value || undefined)
    }
    page.value = 1
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  if (auth.isSuper) {
    try {
      tenants.value = await tenantsApi.list()
    } catch {
      // 租户列表加载失败不阻塞钱包列表。
    }
  }
  await load()
})

const dialogVisible = ref(false)
const opType = ref<'recharge' | 'refund'>('recharge')
const saving = ref(false)
const formRef = ref<FormInstance>()
const form = reactive({
  userId: 0,
  tenantId: 0,
  amountYuan: 0,
  method: 'cash',
  voucherNo: '',
  remark: '',
})
const opUserLabel = ref('')

/**
 * 单次充值/退款金额上限（元），与后端 maxWalletAmountCents（100 万元）一致。
 *
 * 前端不限制的话，用户能输入 999999999 元，点提交后端才报「单次金额超出上限」——
 * 白填一遍。放在输入框上限制 + 校验提示，问题在输入时就暴露。
 */
const MAX_AMOUNT_YUAN = 1_000_000

const rules: FormRules = {
  amountYuan: [
    { required: true, message: '请输入金额', trigger: 'blur' },
    {
      validator: (_rule, value: number, callback) => {
        if (value === undefined || value === null) {
          callback(new Error('请输入金额'))
          return
        }
        if (value <= 0) {
          callback(new Error('金额必须大于 0'))
          return
        }
        if (value > MAX_AMOUNT_YUAN) {
          callback(new Error(`单次金额不能超过 ${MAX_AMOUNT_YUAN} 元`))
          return
        }
        callback()
      },
      trigger: 'blur',
    },
  ],
}

function openOp(type: 'recharge' | 'refund', row: Wallet) {
  opType.value = type
  opUserLabel.value = `${row.name || row.phone || '未知用户'}（${row.phone || '—'}）`
  Object.assign(form, {
    userId: row.userId || 0,
    tenantId: Number(row.tenantId || tenants.value[0]?.id || 0),
    amountYuan: 0,
    method: 'cash',
    voucherNo: '',
    remark: '',
  })
  dialogVisible.value = true
}

async function submit() {
  if (!formRef.value) return
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  const payload: WalletOpPayload = {
    userId: form.userId,
    amountCents: yuanToCents(form.amountYuan),
    method: form.method,
    voucherNo: form.voucherNo,
    remark: form.remark,
  }
  if (auth.isSuper && form.tenantId > 0) payload.tenantId = form.tenantId
  try {
    await ElMessageBox.confirm(
      `确认${opType.value === 'recharge' ? '充值' : '退款'} ¥${form.amountYuan}？此操作会直接变更用户余额。`,
      opType.value === 'recharge' ? '充值确认' : '退款确认',
      { type: 'warning' },
    )
  } catch {
    return
  }
  saving.value = true
  try {
    if (opType.value === 'recharge') await walletsApi.recharge(payload)
    else await walletsApi.refund(payload)
    ElMessage.success(opType.value === 'recharge' ? '充值成功' : '退款成功')
    dialogVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.user-display {
  font-weight: 600;
}
.frozen-amount {
  color: #e6a23c;
  font-weight: 600;
}
</style>
