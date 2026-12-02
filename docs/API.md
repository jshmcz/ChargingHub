# ChargingHub API 契约（v1）

基础路径 `/api`。除登录外所有请求带 `Authorization: Bearer <token>`。
金额一律用**分**（整数），时间用 ISO 8601 字符串（本地时区 Asia/Shanghai）。

响应统一格式：

```json
{ "code": 0, "message": "ok", "data": {} }
```

失败时 `code != 0`，HTTP 状态为 400/401/403/404/409/500。

## 角色

| role | 说明 |
| --- | --- |
| `super` | 平台超管，管理租户 |
| `tenant_admin` | 租户管理员，全量业务权限（含预约管理、充值/退款、SMTP） |
| `operator` | 已并入 `tenant_admin`，不再新建；历史账号按租户管理员对待 |
| `user` | 充电用户，只能看自己的数据 |

## 认证

- `POST /api/login` body `{username, password, deviceId, tenantId?}` → `{token, role, tenantId, user:{id,phone,email,name}}`
  - 页面不需要填写 `tenantId`；同一账号属于多个租户时按“租户管理员 → 操作员 → 充电用户 → 租户ID升序”自动选择主租户。API 仍可显式传 `tenantId` 指定租户。
  - 同 deviceId 重复登录复用原会话；不同 deviceId 登录踢掉该用户全部旧会话。
- `GET /api/me` → 同上（无 token 字段）
- `POST /api/logout`

## 超管

- `GET /api/tenants`，`PUT /api/tenants/{id}` body `{name,status}`
- `POST /api/tenants` body `{name,status,adminName,adminPhone,adminEmail,adminPassword}`：一步创建租户+管理员账号，租户ID自增，管理员自动关联该租户（role=tenant_admin），用 adminPhone/adminPassword 登录即自动归属该租户。`adminEmail` 用于接收通知。返回 `{id,name,adminPhone,adminUserId}`
- `POST /api/users` body `{phone,email,password,role,tenantId,name}`（超管/租户管理员创建用户；超管需传 tenantId，列表对超管显示全部租户用户并带 tenantName）
- 超管（role=super）拥有全部接口权限；各列表接口（场站/桩/枪/用户/钱包/流水/预约/订单/通知）对超管返回全部租户数据并带 tenantName/tenantId。超管写操作需显式传 tenantId（场站/钱包），桩按所属场站反推租户。
- `GET|PUT /api/platform/config`（仅超管）：全局对外域名，用于生成二维码。body `{baseUrl}`，如 `https://ff.dadaf.com:9010`。必须先配置才能下载二维码。

## 租户管理（tenant_admin / operator）

用户由租户创建；**钱包在首次充值时自动创建**，建用户时不建：

- `POST /api/users` body `{phone,email,password,name,confirmPhone?}` → `{id,phone,email,name}`
  - 若该手机号已属于其他租户，须传 `confirmPhone` 且等于完整手机号才能关联到本租户（防止误把他人加进来）。未传时返回 409 提示。
- `GET /api/users?keyword=` → 用户列表（含钱包余额）
- `PUT /api/users/{id}` body `{status,email,name}`

场站 / 桩 / 枪：

- `GET /api/stations?keyword=`；keyword 按场站名称、地址、地区、所属租户名模糊过滤（权限范围不变）。
- `GET|POST /api/stations`；POST body：
  `{name,address,areaCode:"320106",areaName:"安徽省 / 合肥市 / 蜀山区",defaultStartTime:"22:00",startThresholdCents:5000,stopThresholdCents:2000,warnThresholdCents:3000,settlementTimeoutHours:24,priceCentsPerKwh:150,serviceFeeCentsPerKwh:50,lossPercent:5,tariffMode:"flat",periods:[]}`
  - `areaCode` 为 6 位行政区划码（PC 端按地址级联选择自动带出），是桩编号前缀。
  - 资费：`tariffMode` 为 `flat`（单一电价）或 `tou`（分时电价）；`priceCentsPerKwh` 为电费单价、`serviceFeeCentsPerKwh` 为服务费单价，单位均为**分/度**整数。
  - 损耗：`lossPercent` 为百分比（0–100，可一位小数，默认 0）。**计费电量 = 表计电量 × (1 + lossPercent/100)**，四舍五入到 Wh；电费与服务费均按计费电量计算。
  - `tou` 模式必须传 `periods`：`[{name:"峰",start:"08:00",end:"22:00",priceCentsPerKwh:150,serviceCentsPerKwh:50}]`。所有时段合起来必须严格覆盖全天 24 小时，无缝隙、无重叠，否则返回 400。`start==end` 视为空时段；结束时间允许 `24:00` 表示当天结束，`XX:59` 结束视为覆盖到该分钟结束（与下一段 `XX+1:00` 衔接）。
- `PUT /api/stations/{id}`（同上字段）
- `GET /api/stations/{id}/tariffs` → `{tariffMode,priceCentsPerKwh,serviceFeeCentsPerKwh,lossPercent,periods:[{id,name,start,end,priceCentsPerKwh,serviceCentsPerKwh}]}`；分时模式额外返回 `currentPriceCentsPerKwh`、`currentServiceFeeCentsPerKwh`、`currentPeriodName`（按北京时间匹配当前时段）。用于编辑回填及用户查看分时价格。
- `GET /api/piles?keyword=`；keyword 按桩编号、所属场站名、所属租户名模糊过滤。
- `POST /api/piles`；POST body `{stationId,gunCount,notifyEnabled?}` → 服务端自动生成桩和枪，**不接受 deviceNo**。列表返回 `notifyEnabled`（桩级邮件通知开关）、`deviceNo`（桩编号）、`stationName`、`gunCount`。
  - 桩编号 14 位 = 场站 `areaCode`(6) + 全局流水(8，补 0)，对应云快充 V1.6 登录帧的 7 字节 BCD；枪编号 16 位 = 桩编号 + 枪序号(2，每桩从 01 起)。
  - 每把枪生成唯一 `qr_token`。返回 `{id,deviceNo,gunCount,gunCodes[],qrTokens[]}`；`secret` 为历史兼容字段，云快充协议不使用，可忽略。
- `PUT /api/piles/{id}` body `{status? ,notifyEnabled?}` → 可单独改状态或邮件通知开关
- `GET /api/guns?stationId=` → 枪列表含 `gunCode`(16位)、`qrToken`
- `GET /api/guns/{id}/qrcode` → 该枪二维码 PNG（内容 = 全局域名 + `/m/#/charge?token=<qrToken>`，单个下载；需先配域名）
- `POST /api/piles/{id}/regenerate-secret`（历史兼容接口；云快充 V1.6 不校验设备密钥，无需调用）

钱包（现金流水，`operator` 无退款/SMTP 权限）：

- `GET /api/wallets?keyword=` → 钱包列表（含 `balanceCents`、`name`、`phone`、`tenantName`）。keyword 按用户姓名或手机号模糊过滤（兼容 `userId` 精确过滤）。超管看全部租户，租户员工看本租户；`user` 角色即使放宽路由也只看自己。
- `GET /api/ledgers?keyword=` → 流水列表，范围与过滤同上；返回 `kind`/`type`（充值 recharge、退款 refund、充电消费 consume/settle）、`bizNo`、`name`、`phone`，以及经办人 `operatorId`/`operatorName`/`operatorPhone`（充值/退款时记录操作的管理员；充电消费为系统自动、无经办人）。
- `POST /api/wallet/recharge` body `{userId,amountCents,method,voucherNo,remark,tenantId?}`（仅 `super`/`tenant_admin`，目标用户必须是对应租户的 `user` 角色）
- `POST /api/wallet/refund` body `{userId,amountCents,method,voucherNo,remark,tenantId?}`（同上）
  - 校验：余额足够；该用户在该租户下无 `charging`/`pending_settle` 订单；无 `pending`/`active` 预约单。已结算历史订单不拦截。

预约与订单：

- `GET /api/reservations?keyword=` → 预约列表；keyword 按用户姓名或手机号模糊过滤（兼容 `userId`）；返回 `gunCode`（18 位枪编号）、`stationName`、`name`、`phone`。租户管理员可查看并取消本租户全部预约。
- `POST /api/reservations` body `{stationId,gunId}`
  - 启动时间 = 场站 `defaultStartTime`；当天已过则顺延次日；用户不可修改。
  - 创建时校验余额 ≥ `startThresholdCents`，枪不可被其他预约/充电占用。
- `POST /api/reservations/{id}/cancel`
- `GET /api/orders?keyword=` → 订单列表；keyword 按用户姓名或手机号模糊过滤（兼容 `userId`）；返回 `stationName`、`gunCode`（18 位枪编号）、`name`、`phone`、`startAt`/`startTime`、`endAt`/`endTime`、`energyWh`（表计电量）、`meteredEnergyWh`、`billedEnergyWh`（计费电量）、`lossPercent`、`energyFeeCents`、`serviceFeeCents`、`tariffDetail`（结算明细：`meteredEnergyWh`/`billedEnergyWh`/`lossPercent`/`lossEnergyWh`，各段 `energyWh` 为表计电量、`billedEnergyWh` 为该段计费电量，`mode` 为 `flat`/`tou`/`flat_fallback`）。
- `POST /api/orders/{id}/settle`（手动结算，`pending_settle` → `settled`）

通知配置：

- `GET|PUT /api/smtp?tenantId=` body `{host,port,username,password,from,encryption:"none|ssl|starttls",enabled}`
  - 前端以「发件邮箱 + 邮箱密码/授权码」为主入口：输入发件邮箱后按域名自动推断 `host`/`port`/`encryption`（QQ→smtp.qq.com:465 ssl、163→smtp.163.com:465 ssl、Gmail→smtp.gmail.com:465 ssl 等），`username`/`from` 默认等于发件邮箱；高级设置可手动覆盖。
  - 租户管理员只能读写本租户配置；平台超管必须通过 `tenantId` 指定目标租户，不能写 `tenant_id=0`。
  - 配置只用于该租户的订单/预约/充电通知；发送前校验收件用户也属于同一租户。
  - 桩级开关：`piles.notifyEnabled`（新建桩可设，后续可改）。充电类通知（预约/启动/结算/预警/停充）携带枪 ID，发送时若所属桩关闭通知则跳过发信，记录状态为 `pile_disabled`；钱包充值/退款通知不受桩开关影响。
- `GET /api/notifications?keyword=` → 发送记录；keyword 按用户姓名或手机号模糊过滤（兼容 `userId`）；返回 `event`、`subject`、`body`、`name`、`phone`、`gunCode`、`status`。

## 用户端

- `GET /api/stations` → 本租户场站（含枪状态、`tariffMode`、`priceCentsPerKwh`、`serviceFeeCentsPerKwh`、`lossPercent`；分时模式额外返回当前时段 `currentPriceCentsPerKwh`/`currentServiceFeeCentsPerKwh`/`currentPeriodName`）
- `GET /api/stations/{id}/tariffs` → 场站资费（含损耗率；分时模式返回各时段单价及当前时段价格）
- `GET /api/my/wallet`（当前租户），`GET /api/my/wallets`（本人在所有租户的钱包余额，含 `tenantName`、`name`、`phone`），`GET /api/my/ledgers`（当前租户，含 `name`/`phone` 与经办人 `operatorName`/`operatorPhone`）
- `GET /api/my/orders`，`GET /api/my/reservations`（与 `/api/orders`、`/api/reservations` 等价，自动按当前用户过滤；订单含电费/服务费/结算明细）
- `GET /api/gun/by-token?token=` → 扫码后按枪令牌定位枪，返回枪编号/场站/状态/当前钱包余额（自动锁定本租户）
- `POST /api/reservations` body `{stationId,gunId}`（同管理员接口，自动绑定当前用户）→ `{id,startAt,status}`
- `POST /api/reservations/{id}/cancel`
- `POST /api/charge/start` body `{gunId}` → `{id,orderId,status}`，立即启动，校验余额 ≥ 场站启动门槛
- `POST /api/charge/stop` body `{gunId}` → 停止 charging 中的订单

## 业务规则（服务端强制）

1. **互踢**：同设备免踢；不同设备登录踢掉该用户所有旧会话。
2. **预约**：场站级固定时刻，用户不可改；当天过点顺延次日；预约单未关闭时禁止退款。
3. **钱包**：tenant_id + user_id 唯一；建用户时不建钱包，首次充值时按当前租户自动创建；所有变动写 append-only 流水；余额以流水为准。
4. **启动**：余额 ≥ 场站 `startThresholdCents`（默认 50 元）。
5. **跨租户同手机号**：用户主档按手机号全局唯一，可在多个租户各有一份关联和独立钱包；其他租户首次关联该手机号时须完整输入手机号二次确认。
6. **编号**：桩号 = 6 位区划码 + 10 位流水 = 16 位；枪号 = 桩号 + 2 位枪序号 = 18 位；设备通信与展示统一用 18 位枪号。
7. **二维码**：内容 = 全局域名 + `/m/#/charge?token=<随机令牌>`；扫码定位按令牌查库；域名由超管前置配置，改域名后旧码失效。
8. **断电**：充电中余额 < 场站 `stopThresholdCents`（默认 20 元）自动断电并生成待结算订单；< `warnThresholdCents`（默认 30 元）发提醒。
9. **退款**：仅退当前余额；存在 `charging` / `pending_settle` 订单或 `pending` / `active` 预约时拒绝；已结算订单不拦截。
10. **结算**：设备上报结束后超过 `settlementTimeoutHours`（默认 24h）自动按最后上报数据结算。
11. **通知**：SMTP 租户级配置，异步发送，事件包括预约提醒、启动成功/失败、充电完成、余额预警、充值/退款到账。
12. **充电资费**：结算金额 = 电费 + 服务费。场站可配置损耗率 `lossPercent`，**计费电量 = 表计电量 × (1 + 损耗率)**（四舍五入到 Wh），电费和服务费均按计费电量计算。单一模式按场站统一单价计费；分时模式按设备上报的累计电量快照差值归入对应时段分别计价，每段差值同样先放大损耗再计价，各时段电费/服务费独立配置且必须覆盖全天 24 小时。费用（分）= 计费电量（Wh）× 单价（分/度）÷ 1000（整数截断）；无有效快照的老订单回退到统一单价，避免漏算。结算明细写入 `tariff_detail`，含表计电量、计费电量、损耗率及各段计费电量；订单与用户端均展示电费、服务费和分段明细。

## 设备侧（非 HTTP）

按《云快充 V1.6 交互协议》实现，TCP 长连接，端口 8768，详见 [DEVICE_PROTOCOL.md](DEVICE_PROTOCOL.md)。

- 标准帧：0x68 + 数据长度 + 序列号 + 加密标志 + 帧类型 + 消息体 + CRC16（低字节在前，从序列号算起）。
- 设备登录仅用 7 字节 BCD 桩编号（14 位），**不校验设备密钥**；桩端只需配置平台生成的桩编号。
- 支持：登录/心跳、计费模型验证与下发（含 48 段分时费率+计损比例）、实时监测、交易记录、远程启停、重启。
- 暂不实现：BMS 过程帧（静默忽略）、离线卡同步、并充、OTA 远程升级。
