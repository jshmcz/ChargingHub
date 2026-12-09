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
  - **登录标识分别精确匹配手机号与邮箱**：只有一侧命中就用该账号；两侧命中同一账号也用它；**两侧命中不同账号时拒绝登录**（输入同时是某人的邮箱和另一个人的手机号，无法判定意图，宁可不放行也不能放行到错误账号）。
  - `users.email` 有**部分唯一索引**（`WHERE email <> ''`）：邮箱全局唯一（可为空），重复邮箱在创建/修改用户时返回 409。
  - **登录限流与锁定**（详见业务规则 22）：失败次数达到阈值返回 **429**（`{"code":429,"message":"登录尝试过于频繁，请在 N 分钟后重试"}`），锁定期间不再执行口令比对。
  - **不存在账号与错误口令的响应完全一致**（同为 401「账号或密码错误」，且耗时量级相同），无法据此枚举已注册账号。
- `GET /api/me` → 同上（无 token 字段）
- `POST /api/logout`
- `PUT /api/me/password` body `{oldPassword,newPassword}` → 自助改密（所有角色）
  - 必须校验原密码；新密码须通过**口令强度校验**（见业务规则 23）。
  - **改密成功后该用户的全部会话立即失效**，客户端需清空本地 token 并跳回登录页。
- `POST /api/users/{id}/password` body `{newPassword}` → 管理员重置口令（超管可重置任意用户；租户管理员仅可重置「本租户关联且未关联其它租户」的用户；任何情况下不得重置平台超管口令）

## 健康检查

- `GET /healthz`（或 `GET /api/health`）→ 免鉴权。DB 可用返回 200 `{"status":"ok"}`，不可用返回 503 `{"status":"degraded"}`。
  - 探针带 2 秒超时：在单连接池（`SetMaxOpenConns(1)`）下，DB 卡死时探针不能反过来把业务请求饿死。

## 超管

- `GET /api/tenants`，`PUT /api/tenants/{id}` body `{name,status}`
- `POST /api/tenants` body `{name,status,adminName,adminPhone,adminEmail,adminPassword}`：一步创建租户+管理员账号，租户ID自增，管理员自动关联该租户（role=tenant_admin），用 adminPhone/adminPassword 登录即自动归属该租户。`adminEmail` 用于接收通知。返回 `{id,name,adminPhone,adminUserId}`
- `POST /api/users` body `{phone,email,password,role,tenantId,name}`（超管/租户管理员创建用户；超管需传 tenantId，列表对超管显示全部租户用户并带 tenantName）
- 超管（role=super）拥有全部接口权限；各列表接口（场站/桩/枪/用户/钱包/流水/预约/订单/通知）对超管返回全部租户数据并带 tenantName/tenantId。超管写操作需显式传 tenantId（场站/钱包），桩按所属场站反推租户。
- `GET|PUT /api/platform/config`（仅超管）：全局对外域名，用于生成二维码。body `{baseUrl}`，如 `https://ff.dadaf.com:9010`。必须先配置才能下载二维码。
- `POST /api/users/{id}/password` body `{newPassword}` → 重置指定用户口令（超管 / 租户管理员）
  - 同样走弱口令校验。
  - **超管**：可重置任意用户；重置后该用户全部会话立即失效。
  - **租户管理员**：仅可重置「本租户关联、且未关联其它租户」的用户；重置后只踢该用户在本租户的会话。
    跨租户用户（同一手机号加入多个租户）返回 403 —— 口令是全局属性，改动会影响其它租户，须由超管处理。
  - 全局角色为 `super` 的账号，任何非超管均不可重置。

## 租户管理（tenant_admin / operator）

用户由租户创建；**钱包在首次充值时自动创建**，建用户时不建：

- `POST /api/users` body `{phone,email,password,name,confirmPhone?}` → `{id,phone,email,name}`
  - 若该手机号已属于其他租户，须传 `confirmPhone` 且等于完整手机号才能关联到本租户（防止误把他人加进来）。未传时返回 409 提示。
- `GET /api/users?keyword=` → 用户列表（含钱包余额）
- `PUT /api/users/{id}` body `{status,email,name}`

场站 / 桩 / 枪：

- `GET /api/stations?keyword=`；keyword 按场站名称、地址、地区、所属租户名模糊过滤（权限范围不变）。
- `GET|POST /api/stations`；POST body：
  `{name,address,areaCode:"320106",areaName:"安徽省 / 合肥市 / 蜀山区",defaultStartTime:"22:00",startThresholdCents:5000,stopThresholdCents:2000,warnThresholdCents:3000,settlementTimeoutHours:24,priceCentsPerKwh:150,serviceFeeCentsPerKwh:50,lossPercent:5,tariffMode:"flat",preAuthCents:0,maxOverdraftCents:0,periods:[]}`
  - `preAuthCents`：**启动预扣（冻结）金额**，单位分，默认 0（不预扣）。启动充电时从用户钱包冻结这笔钱，可用余额随之下降；结算时按实际消费冲销、多余部分解冻。设为 0 表示保持旧行为（不做预扣）。
  - `maxOverdraftCents`：**本场站允许的最大透支额度**，单位分，默认 0 表示沿用系统默认（20000 分 = 200 元）。优先级：钱包自定义额度 > 场站配置 > 系统默认。
  - `areaCode` 为 6 位行政区划码（PC 端按地址级联选择自动带出），是桩编号前缀。
  - 资费：`tariffMode` 为 `flat`（单一电价）或 `tou`（分时电价）；`priceCentsPerKwh` 为电费单价、`serviceFeeCentsPerKwh` 为服务费单价，单位均为**分/度**整数。
  - 损耗：`lossPercent` 为百分比（0–100，可一位小数，默认 0）。**计费电量 = 表计电量 × (1 + lossPercent/100)**，四舍五入到 Wh；电费与服务费均按计费电量计算。
  - `tou` 模式必须传 `periods`：`[{name:"峰",start:"08:00",end:"22:00",priceCentsPerKwh:150,serviceCentsPerKwh:50}]`。所有时段合起来必须严格覆盖全天 24 小时，无缝隙、无重叠，否则返回 400。`start==end` 视为空时段；结束时间允许 `24:00` 表示当天结束，`XX:59` 结束视为覆盖到该分钟结束（与下一段 `XX+1:00` 衔接）。
- `PUT /api/stations/{id}`（同上字段）
- `GET /api/stations/{id}/tariffs` → `{tariffMode,priceCentsPerKwh,serviceFeeCentsPerKwh,lossPercent,periods:[{id,name,start,end,priceCentsPerKwh,serviceCentsPerKwh}]}`；分时模式额外返回 `currentPriceCentsPerKwh`、`currentServiceFeeCentsPerKwh`、`currentPeriodName`（按北京时间匹配当前时段）。用于编辑回填及用户查看分时价格。
- `GET /api/piles?keyword=`；keyword 按桩编号、所属场站名、所属租户名模糊过滤。
  - 返回字段中 `status` 是**设备连通状态**（`pending` 未接入 / `online` 心跳正常 / `offline` 心跳超时），由设备心跳自动维护，运营侧不可手工设置；`enabled` 是**运营启用开关**（布尔），两者互相独立。
- `POST /api/piles`；POST body `{stationId,gunCount,notifyEnabled?}` → 服务端自动生成桩和枪，**不接受 deviceNo**。列表返回 `notifyEnabled`（桩级邮件通知开关）、`deviceNo`（桩编号）、`stationName`、`gunCount`。
  - 桩编号 14 位 = 场站 `areaCode`(6) + 全局流水(8，补 0)，对应云快充 V1.6 登录帧的 7 字节 BCD；枪编号 16 位 = 桩编号 + 枪序号(2，每桩从 01 起)。
  - 每把枪生成唯一 `qr_token`。返回 `{id,deviceNo,gunCount,gunCodes[],qrTokens[]}`。
    **桩没有密钥字段**：云快充 V1.6 登录帧（0x01）只含桩编号与 CRC，历史遗留的 `secret` 列已从数据库删除，接口也不再返回。
- `PUT /api/piles/{id}` body `{enabled?,notifyEnabled?}` → 改启用开关或邮件通知开关。
  - `enabled=false` 表示**停用该桩**：不再接受新的充电启动（扫码启动、预约、预约到点自动启动都会被拒），但设备仍可连接并上报心跳，`status` 不受影响。停用不会中断进行中的订单。
  - 兼容旧客户端：仍接受 `status` 字段，`active`/`disabled` 会被翻译成 `enabled`；传 `pending`/`online`/`offline` 会被忽略（设备态只能由心跳维护）；其它取值返回 400。
- `GET /api/guns?stationId=` → 枪列表含 `gunCode`(16位)、`qrToken`、`pileEnabled`（所属桩是否启用）
- `GET /api/guns/{id}/qrcode` → 该枪二维码 PNG（内容 = 全局域名 + `/m/#/charge?token=<qrToken>`，单个下载；需先配域名）

钱包（现金流水，`operator` 无退款/SMTP 权限）：

- `GET /api/wallets?keyword=` → 钱包列表（含 `balanceCents`、`frozenCents`（预扣冻结）、`availableCents`（可用余额 = 余额 - 冻结）、`name`、`phone`、`tenantName`）。keyword 按用户姓名或手机号模糊过滤（兼容 `userId` 精确过滤）。超管看全部租户，租户员工看本租户；`user` 角色即使放宽路由也只看自己。
- `GET /api/ledgers?keyword=` → 流水列表，范围与过滤同上；返回 `kind`/`type`（充值 recharge、退款 refund、充电消费 consume/settle）、`bizNo`、`name`、`phone`，以及经办人 `operatorId`/`operatorName`/`operatorPhone`（充值/退款时记录操作的管理员；充电消费为系统自动、无经办人）。
- `POST /api/wallet/recharge` body `{userId,amountCents,method,voucherNo,remark,tenantId?}`（仅 `super`/`tenant_admin`，目标用户必须是对应租户的 `user` 角色）
- `POST /api/wallet/refund` body `{userId,amountCents,method,voucherNo,remark,tenantId?}`（同上）
  - 校验：余额足够；该用户在该租户下无 `charging`/`pending_settle` 订单；无 `pending`/`active` 预约单；**钱包没有预扣冻结金额**。已结算历史订单不拦截。
  - 客户端传入的 `bizNo` 只作幂等票据，服务端会加 `类型:租户ID:` 前缀后落库（充值 `recharge` / 退款 `refund`），因此客户端无法占用服务端结算用的 `CS+订单号` 命名空间。单号只允许 `[A-Za-z0-9_-]`，最长 64 位。

预约与订单：

- `GET /api/reservations?keyword=` → 预约列表；keyword 按用户姓名或手机号模糊过滤（兼容 `userId`）；返回 `gunCode`（16 位枪编号）、`stationName`、`name`、`phone`。租户管理员可查看并取消本租户全部预约。
- `POST /api/reservations` body `{stationId,gunId}`
  - 启动时间 = 场站 `defaultStartTime`；当天已过则顺延次日；用户不可修改。
  - 创建时校验余额 ≥ `startThresholdCents`，枪不可被其他预约/充电占用。
- `POST /api/reservations/{id}/cancel`
- `GET /api/orders?keyword=` → 订单列表；keyword 按用户姓名或手机号模糊过滤（兼容 `userId`）；返回 `stationName`、`gunId`、`stationId`、`gunCode`（16 位枪编号）、`tradeNo`（桩端交易流水号，32 位，与桩屏显示一致，用于人工对账）、`name`、`phone`、`startAt`/`startTime`、`endAt`/`endTime`、`energyWh`（表计电量）、`meteredEnergyWh`、`billedEnergyWh`（计费电量）、`lossPercent`、`energyFeeCents`、`serviceFeeCents`、`tariffDetail`（结算明细：`meteredEnergyWh`/`billedEnergyWh`/`lossPercent`/`lossEnergyWh`，各段 `energyWh` 为表计电量、`billedEnergyWh` 为该段计费电量，`mode` 为 `flat`/`tou`/`flat_fallback`）。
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
- `GET /api/my/wallet`（当前租户，返回 `balanceCents`/`frozenCents`/`availableCents`），`GET /api/my/wallets`（本人在所有租户的钱包余额，含 `tenantName`、`name`、`phone`、`frozenCents`、`availableCents`），`GET /api/my/ledgers`（当前租户，含 `name`/`phone` 与经办人 `operatorName`/`operatorPhone`）
- `GET /api/my/orders`，`GET /api/my/reservations`（与 `/api/orders`、`/api/reservations` 等价，自动按当前用户过滤；订单含电费/服务费/结算明细）
- `GET /api/gun/by-token?token=` → 扫码后按枪令牌定位枪，返回枪编号/场站/状态/钱包余额（自动锁定本租户）。`balanceCents` 是**可用余额**，`totalBalanceCents` 是账面余额，`frozenCents` 是预扣冻结额
- `POST /api/reservations` body `{stationId,gunId}`（同管理员接口，自动绑定当前用户）→ `{id,startAt,status}`
- `POST /api/reservations/{id}/cancel`
- `POST /api/charge/start` body `{gunId}` → `{id,orderId,status}`，立即启动。校验**可用余额** ≥ 场站启动门槛 + 启动预扣额；**充电桩必须在线**（离线桩的启机指令会等桩恢复联网后才补发，可能在用户已离开的车位上凭空开充，因此直接拒绝 409）；桩被停用同样拒绝
- `POST /api/charge/stop` body `{gunId}` → 停止 charging 中的订单

## 报表与导出

所有接口都按当前角色自动限定数据范围（超管全部 / 租户管理员本租户 / 用户仅本人）。
日期参数 `from`/`to` 格式 `YYYY-MM-DD`，`to` 含当天。

- `GET /api/dashboard/stats` → 看板聚合指标（**不受列表接口 LIMIT 500 影响**）：
  `{today:{orders,revenueCents,energyWh,settledOrders}, month:{...}, total:{orders}, running:{chargingOrders,pendingSettleOrders,activeReservations}, devices:{piles,online,offline,pending}, wallet:{totalBalanceCents,frozenCents,userCount}, trend:[{date,orders,revenueCents,energyWh}]}`
  - `trend` 是近 30 天收入趋势。
- `GET /api/reports/orders?groupBy=day|user|station&from=&to=` → 订单聚合报表：
  `{groupBy,label,rows:[{key,orders,energyWh,amountCents,energyFeeCents,serviceFeeCents,settledOrders,chargingOrders,name?,phone?}]}`
- `GET /api/reports/reconciliation?from=&to=` → 资金对账报表：
  `{summary:{rechargeCents,refundCents,consumeCents,netCents}, rows:[{userId,name,phone,rechargeCents,refundCents,consumeCents,derivedBalanceCents,balanceCents,frozenCents,diffCents}]}`
  - **不变量**：钱包余额 = Σ流水金额（充值 - 退款 - 消费）。`diffCents` = 实际余额 - 流水推导余额，非 0 即为账实不符（余额被绕过流水直接改写），需要人工核查。
- `GET /api/orders/export?from=&to=` → 订单明细 CSV（附件下载）
- `GET /api/ledgers/export?from=&to=` → 资金流水 CSV（附件下载）
- `GET /api/reports/reconciliation/export?from=&to=` → 资金对账 CSV（附件下载）

CSV 约定：UTF-8 **带 BOM**（Excel 打开中文不乱码）、CRLF 换行、字段按 RFC 4180 转义；
以 `=` `+` `-` `@` 开头的字段会被加 `'` 前缀，防止 Excel 把内容当公式执行。

## 业务规则（服务端强制）

1. **互踢**：同设备免踢；不同设备登录踢掉该用户所有旧会话。
2. **预约**：场站级固定时刻，用户不可改；当天过点顺延次日；预约单未关闭时禁止退款。
3. **钱包**：tenant_id + user_id 唯一；建用户时不建钱包，首次充值时按当前租户自动创建；所有变动写 append-only 流水；余额以流水为准。
4. **启动**：**可用余额** ≥ 场站 `startThresholdCents`（默认 50 元）+ 场站 `preAuthCents`（启动预扣，默认 0）。
   - 可用余额 = 账面余额 - 预扣冻结额。预扣在启动时与建订单同事务完成；结算时同一事务内冲销。
   - 充电桩必须在线才能启动；离线桩返回 409（启机指令会等桩恢复联网后补发，可能在用户已离开的车位上凭空开充）。
5. **跨租户同手机号**：用户主档按手机号全局唯一，可在多个租户各有一份关联和独立钱包；其他租户首次关联该手机号时须完整输入手机号二次确认。
6. **编号**：桩号 = 6 位区划码 + 8 位流水 = 14 位；枪号 = 桩号 + 2 位枪序号 = 16 位；设备通信与展示统一用 16 位枪号。
7. **二维码**：内容 = 全局域名 + `/m/#/charge?token=<随机令牌>`；扫码定位按令牌查库；域名由超管前置配置，改域名后旧码失效。
8. **断电**：充电中**可用余额** < 场站 `stopThresholdCents`（默认 20 元）自动断电并生成待结算订单；< `warnThresholdCents`（默认 30 元）发提醒。
9. **退款**：仅退当前余额，且必须为未闭合订单保留足够的待扣金额。
   - 钱包有预扣冻结额时拒绝（冻结的钱已被订单占用，退走会导致结算透支）。
   - 未闭合订单按「预估待扣金额」折算额度：`charging` 与 `pending_settle`（0x3B 已确认终值）按表计电量 × 场站损耗与电价折算；`pending_settle` 但电量未确认（用户刚停止、0x3B 未到）按启动时的预扣额保守估算。
   - 退款金额超过「余额 − 待扣额度」时拒绝，并在报错中给出可退上限；存在 `pending` / `active` 预约时拒绝；已结算订单不拦截。
10. **结算**：**订单一结束就进入结算流程，不再等超时**。
    - 桩端 0x3B 交易记录到达（`energy_final=1`）→ 调度器立即按桩端权威电量结算，用户的钱当场扣、预扣当场冲销。
    - 用户手动停止后 0x3B 未到 → 等待窗口（`CHARGE_STALE_MINUTES`，默认 30 分钟）内等桩端补报；超时仍未到达则按最后一次遥测电量结算（宁可少收，也不能让订单永远挂着）。
    - 掉线看门狗收口的订单立即结算。
    - 结算失败（如透支超限）时订单留在待结算，按指数退避重试（2/4/8/16/32 分钟，封顶 30 分钟），避免每 10 秒刷屏。
    - 早期实现只对「超过 `settlementTimeoutHours`（默认 24h）」的待结算订单结算，导致用户刚充完电钱不扣、预扣冻结额长期占用可用余额、且「存在未闭合订单」把退款一并挡住 —— 用户被卡住一整天。
11. **通知**：SMTP 租户级配置，异步发送，事件包括预约提醒、启动成功/失败、充电完成、余额预警、充值/退款到账。
12. **充电资费**：结算金额 = 电费 + 服务费。场站可配置损耗率 `lossPercent`，**计费电量 = 表计电量 × (1 + 损耗率)**（四舍五入到 Wh），电费和服务费均按计费电量计算。单一模式按场站统一单价计费；分时模式按设备上报的累计电量快照差值归入对应时段分别计价，各时段电费/服务费独立配置且必须覆盖全天 24 小时。
    - **费率按下单时快照**：订单建立时冻结当时的电价/服务费/损耗率/分时时段表（`orders.tariff_snapshot`），结算一律用这份快照。充电期间改价或调整尖峰平谷的时段划分，都不会追溯影响已开始（或已完成）的订单 —— 用户按下单时的价计费。升级前的存量订单没有快照，结算时回退到场站当前费率。
    - **取整口径统一**：费用（分）= 计费电量（Wh）× 单价（分/度）÷ 1000，**整除只做一次**。分时模式下各段先累加「Wh×分/度」的分子、最后统一除以 1000，各段展示金额用累计分子做差，因此各段之和恰好等于总额，一分不丢。早期实现每段各自整除，48 段（协议 `0x0A` 的半小时段数）累计可少收约 41 分/单，且与统一价模式口径不一致。
    - 无有效快照的老订单回退到统一单价，避免漏算。结算明细写入 `tariff_detail`，含表计电量、计费电量、损耗率及各段计费电量；订单与用户端均展示电费、服务费和分段明细。
13. **同名时段价格必须一致**：云快充 `0x0A` 计费模型只有尖/峰/平/谷四档费率槽，同名的两段（如早峰+晚峰）若电价或服务费不同，桩屏只能显示其中一档，与平台按时间匹配的账单必然对不上。配置入口因此拒绝同名不同价的时段；同名同价允许（`POST/PUT /api/stations` 返回 400 提示）。
14. **时段边界必须对齐到半小时**：协议 `0x0A` 只有 48 个半小时段（00:00 起每 30 分钟一段），桩屏只能按 `:00`/`:30` 切换费率。平台侧同样把时刻向下取整到半小时槽再匹配时段，保证「桩屏显示价 = 平台扣费价」。因此时段起止时间必须对齐到半小时（`:00` 或 `:30`），否则会出现同一段时间两边显示不同电价的钱款争议；配置不对齐的时段在 `POST/PUT /api/stations` 返回 400 提示。结束时间写 `06:59` 等价于 `07:00`（覆盖到该分钟结束），属对齐写法，放行。
15. **停用桩与停用场站**：`piles.enabled=false`（停用桩）或 `stations.status != 'active'`（停用场站）时，扫码启动、创建预约、预约到点自动启动都会被拒（409）。停用不影响设备心跳与进行中的订单。
16. **枪与订单状态收口**：枪的释放只有三个入口 —— 桩端上报结束（0x3B）、用户/运营手动停止或余额断电、掉线看门狗超时收口。三者都会同时把订单转为待结算、把枪置空闲、关闭该枪上的活跃预约。
17. **掉线看门狗**：充电订单超过 `CHARGE_STALE_MINUTES`（默认 30 分钟）没有任何 0x13 遥测上报，即判定为异常结束：订单转待结算、按最后上报电量结算、释放枪并通知用户。不这样处理的话，桩断网或启机未成功时订单会永远停在 `charging` —— 该枪被永久判为占用、订单永远不结算、预扣的余额永远冻结。
18. **指令有效期**：设备指令带 TTL（启机 10 分钟、停机 2 小时、其它 1 小时），超时未送达的指令在桩恢复联网时不再补发，标记为 `expired`。
19. **结算幂等**：同一订单只产生一笔消费流水（单号 `CS+订单号`）。命中幂等查询时必须校验流水的 `kind=consume` 且钱包/用户与订单一致，否则拒绝结算（防止客户端用一笔充值占住单号、白嫖充电）。
20. **租户停用**：`tenants.status != 'active'` 时，该租户用户不能登录（403）、不能启动充电、不能创建预约（409）。停用租户是运营的欠费停服手段，此前 `tenants.status` 只被写不被读，停用形同虚设。
21. **超管跨租户兜底**：超管可见并操作全部租户的数据 —— 手动结算、取消预约、停止充电均按全租户查询（超管的 `TenantID` 恒为 0，早期一律按 `tenant_id = TenantID` 过滤，导致超管这些操作永远 404）。非超管仍锁定本租户。
22. **登录限流与锁定**：登录失败按两个维度独立计数，任意一个达到阈值即锁定并返回 429。
    - **账号维度**（键 = 归一化后的登录名，转小写并去首尾空白）：连续失败达到 `LOGIN_MAX_ACCOUNT_FAILS`（默认 5）次即锁定 `LOGIN_LOCK_MINUTES`（默认 15）分钟。
    - **IP 维度**（键 = 来源 IP）：失败达到 `LOGIN_MAX_IP_FAILS`（默认 20）次即锁定，用于挡住「一个 IP 换着账号批量试口令」的喷洒攻击；设为 `0` 可关闭该维度。
    - **失败计数带统计窗口** `LOGIN_FAIL_WINDOW_MINUTES`（默认 15 分钟）：距上次失败超过窗口的，计数归零重新计算。
    - **登录成功后清零账号维度的计数**（IP 维度不清 —— 那代表「这个 IP 在乱试口令」，一次成功登录不该把痕迹洗掉）。
    - **计数键用登录名而不是 userID**：若用 userID，探测不存在的账号时永远计不到失败次数，「账号存在」（会被锁定）与「账号不存在」（永不锁定）就有了可区分的差异 —— 差异本身就是枚举信道。
    - **来源 IP 默认取 `RemoteAddr`**，不采信 `X-Forwarded-For`（该头可被任意伪造，采信等于让攻击者随意切换来源绕过 IP 维度）。部署在 Nginx 等反代之后时设置 `TRUST_PROXY=true` 才采信反代头。
    - 锁定期间的请求在查库前即被拒绝，不再消耗 bcrypt 与数据库查询；失败事件写入审计日志（`login failed scope=... key=... fails=...`）。
23. **账号枚举防护**：登录接口对「账号不存在」与「口令错误」返回**完全一致**的响应 —— 同为 401、同一句「账号或密码错误」、**同一量级的响应耗时**。
    - 账号不存在时同样执行一次 bcrypt 比对（对比固定的假哈希），使两条路径耗时落在同一量级。实测：修复前「不存在」约 0.25ms、「存在」约 61ms（快 246 倍，攻击者用几十个候选手机号测响应时间即可判断哪些号码已注册）；修复后两者均约 61ms。
    - 账号被停用（`status != 'active'`）时同样走完整比对，不因提前返回而泄露存在性。
24. **口令强度校验覆盖全部创建路径**：口令强度规则为「至少 8 位 + 至少包含字母/数字/符号中的两类 + 排除常见弱口令」，在**所有**设置口令的入口强制执行 —— 自助改密、管理员重置口令、创建充电用户、创建租户（管理员初始口令）、首次部署创建超管（`ADMIN_INITIAL_PASSWORD`）。
    - 此前强度校验只在改密/重置两条路径生效，创建路径完全绕过 —— 结果是「新建的账号」用运营随手敲的弱口令，「改过的账号」才是强口令，安全性取决于用户走哪条路。
    - `ADMIN_INITIAL_PASSWORD` 不合规时**程序直接拒绝启动**并说明原因（留空该环境变量则自动生成一次性随机口令）。
    - 纯数字（`12345678`）与纯字母（`abcdefgh`）这类长度达标但仍在字典爆破表里的口令同样被拒。

## 设备侧（非 HTTP）

按《云快充 V1.6 交互协议》实现，TCP 长连接，端口 35447，详见 [DEVICE_PROTOCOL.md](DEVICE_PROTOCOL.md)。

- 标准帧：0x68 + 数据长度 + 序列号 + 加密标志 + 帧类型 + 消息体 + CRC16（低字节在前，从序列号算起）。
- 设备登录仅用 7 字节 BCD 桩编号（14 位），**不校验设备密钥**；桩端只需配置平台生成的桩编号。
- 支持：登录/心跳、计费模型验证与下发（含 48 段分时费率+计损比例）、实时监测、交易记录、远程启停、重启。
- 暂不实现：BMS 过程帧（静默忽略）、离线卡同步、并充、OTA 远程升级。