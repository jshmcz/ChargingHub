<script setup lang="ts">
import { Cell, CellGroup, NavBar, Tag } from 'vant'
import { useAuthStore } from '@/stores/auth'
import { roleText } from '@/utils/format'

const auth = useAuthStore()
</script>

<template>
  <div class="page--plain">
    <NavBar title="管理后台" />

    <div class="card card--pad admin-head">
      <div class="row-between">
        <span>当前角色</span>
        <Tag type="primary" size="medium">{{ roleText(auth.role) }}</Tag>
      </div>
      <div class="row-between admin-line">
        <span>租户 ID</span>
        <span class="muted ellipsis tenant-id">{{ auth.tenantId || '-' }}</span>
      </div>
    </div>

    <CellGroup inset>
      <Cell title="用户管理" label="查询、创建与编辑用户" icon="friends-o" is-link to="/admin/users" />
      <Cell title="场站管理" label="场站、充电桩与充电枪" icon="shop-o" is-link to="/admin/stations" />
      <Cell title="预约管理" label="查看与取消本租户预约" icon="calendar-o" is-link to="/admin/reservations" />
      <Cell title="充值 / 退款" label="钱包余额与现金流水" icon="balance-list-o" is-link to="/admin/wallet" />
      <Cell
        v-if="auth.canConfigSmtp"
        title="SMTP 邮件配置"
        label="租户自己的发件邮箱与授权码"
        icon="bell-o"
        is-link
        to="/admin/smtp"
      />
    </CellGroup>

    <div class="card card--pad admin-note">
      <p class="muted">租户管理员可管理用户、场站、预约与资金。</p>
      <p class="muted">所有金额以分为单位提交，页面展示时换算为元。</p>
    </div>
  </div>
</template>

<style scoped>
.admin-head {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.admin-line {
  font-size: 13px;
}

.tenant-id {
  max-width: 60%;
}

.admin-note p {
  margin: 4px 0;
  line-height: 1.5;
}
</style>
