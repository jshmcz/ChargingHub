# ChargingHub

个人用的多租户充电桩管理系统。后端 Go，PC 管理端 Vue 3 + TypeScript + Pinia + Element Plus，手机端 Vue 3 + TypeScript + Pinia + Vant（H5，手机浏览器打开）。

## 已实现的核心规则

1. **用户互踢**：同一设备重复登录复用会话；不同设备登录踢掉该用户全部旧会话。
2. **多租户**：用户身份全局共用（手机号唯一），每个租户各自创建关联用户与独立钱包；所有业务表带 `tenant_id`，后端强制过滤。
3. **预约**：用户可选；场站级固定启动时刻，用户不可改；当天过点自动顺延次日；有预约单时禁止退款。
4. **钱包**：线下充值/退款全部走 append-only 流水；退款只退当前余额；存在充电中/待结算订单或未关闭预约单时拒绝退款，已结算历史订单不拦截。
5. **余额控制**：启动门槛默认 50 元，低于 20 元自动断电，低于 30 元邮件预警；三个阈值均可在场站配置。
   判定一律基于**可用余额**（账面余额 − 预扣冻结额）。场站还可配置**启动预扣**（冻结一笔金额，结算时冲销）与**最大透支额度**。
6. **结算**：桩端 0x3B 交易记录到达即自动按权威电量结算（无需人工干预）；用户手动停止后等桩端补报终值，超时未到则按最后一次遥测电量结算；也支持手动结算。结算失败按指数退避重试。
7. **SMTP 通知**：租户级配置 + 桩级开关（每个桩可单独关闭邮件通知），异步发送，记录每次发送状态。事件包括 `reserved`/`reservation_cancelled`/`reservation_failed`、`charge_started`/`charge_stopped`/`auto_stopped`、`settled`、`low_balance`、`recharge`/`refund`。
8. **设备接入**：按云快充 V1.6 标准实现 TCP 网关（35447），支持 0x68 标准帧、BCD 桩号登录（无需密钥）、心跳、计费模型下发（48 段分时费率，计损比例按协议置 0）、实时监测、交易记录、远程启停与指令补发；损耗由平台按场站百分比统一计算，桩端计损值不重复计入。BMS 过程帧静默忽略，暂不做离线卡、并充、OTA。
9. **角色**：平台超管 / 租户管理员 / 充电用户三种；原"操作员"已并入租户管理员。租户管理员拥有本租户全部业务权限（含预约、充值/退款、SMTP）。
10. **报表与对账**：看板指标走 SQL 聚合（不受列表 LIMIT 影响）；支持订单/流水/对账 CSV 导出、订单按天/用户/场站聚合报表、资金对账报表（自动算出「实际余额 − 流水推导余额」的差额，非 0 即账实不符）。
11. **状态收口**：枪的释放统一由三个入口负责（桩端 0x3B、手动/断电停止、掉线看门狗），三者都会同时收口订单、释放枪、关闭预约；充电订单超过 30 分钟无遥测上报会被判定异常结束并结算，避免枪被永久锁死。
12. **计费口径**：订单建立时**冻结当时的费率快照**（电价/服务费/损耗率/分时时段表），结算一律用这份快照 —— 充电期间改价不会追溯影响已开始或已完成的订单。分时模式的各段先累加「Wh×分/度」分子、最后统一整除一次，各段之和恰好等于总额，一分不丢（早期每段各自整除，48 段累计可少收约 41 分/单）。时段起止必须对齐到半小时（`:00`/`:30`），平台与桩屏按同一口径切档，杜绝「桩屏价 ≠ 扣费价」的钱款争议。
13. **登录安全**：登录失败按**账号 + 来源 IP** 双维度计数，达到阈值即锁定并返回 429；登录成功后清零账号维度计数。「账号不存在」与「口令错误」的响应完全一致（状态码、文案、**响应耗时**），无法据此枚举已注册账号。口令强度校验覆盖**全部**创建路径（改密、重置、创建用户、创建租户、首次部署创建超管），不再出现「新建账号用弱口令、改过的账号才是强口令」的情况。

## 本地运行

```bash
# 后端
go mod tidy
go run ./cmd/server

# 前端开发（两个终端）
cd web/admin && npm install && npm run dev
cd web/mobile && npm install && npm run dev
```

后端默认监听 8080（HTTP API + PC 管理端）与 35447（设备网关）。PC 管理端 `http://localhost:8080/`，手机端 `http://<服务器>:8080/m/`。

首次启动会自动创建超级管理员 `admin`，初始口令为**一次性随机生成并打印到启动日志**（只出现一次），
或用环境变量 `ADMIN_INITIAL_PASSWORD` 指定。**没有 `admin/admin123` 这套默认口令**，请从日志里取口令并在登录后立即修改。

## 编译与部署

代码推送到 GitHub 后：

1. 推送 `v*` 标签（例如 `git tag v1.8.1 && git push origin v1.8.1`），或在仓库 → Actions → **Build ChargingHub** → **Run workflow**
2. 手动触发时填写 `image_tag`（例如 `v1.8.1`）→ 点绿色按钮
3. 编译成功后镜像推送到 `ghcr.io/jshmcz/charginghub:<image_tag>`；
   **只有推送正式 `v*` 标签时才会额外推 `:latest`**，手动触发不会覆盖生产用的 `latest`

> CI 说明：PR 只会跑后端测试与前端类型检查/构建，**不会构建镜像、也不会登录 GHCR**；
> 写权限（`packages: write`）只授予真正推镜像的 build 作业。

在服务器/NAS 上：

```bash
mkdir -p charginghub && cd charginghub
# 修改 docker-compose.yml 中的 SECRET_KEY 和 image tag
docker compose up -d
docker compose logs -f
```

升级只需改 `docker-compose.yml` 的 `image` 标签，然后 `docker compose up -d`。

### 数据目录属主（重要）

容器内的服务进程以非 root 用户 `app`（uid/gid 10001）运行，
但 compose 用的是 bind mount（`./data:/app/data`），**宿主目录的属主会覆盖镜像里的属主**——
若 `./data` 属于 root，SQLite 会直接报 `unable to open database file` 起不来。

镜像的启动脚本会先以 root 进入、把数据目录 `chown` 成 10001:10001，再降权执行服务进程，
所以**正常情况下不需要手工处理**。只有当宿主机启用了 `root_squash`（NAS 共享目录常见）或只读挂载、
导致 chown 失败时，才需要手动执行一次：

```bash
sudo chown -R 10001:10001 ./data
```

### 数据库备份（WAL 模式）

数据库开启了 SQLite WAL（`journal_mode=WAL`），数据不只在 `charginghub.db` 里，
最近的写入还留在同目录的 `charginghub.db-wal`（预写日志）和 `charginghub.db-shm`（共享内存索引）两个文件里。
**只复制 `.db` 文件会丢掉尚未 checkpoint 的事务**，恢复后可能出现「订单在桩端有、平台没有」的对不上。

备份方式二选一：

```bash
# 方式一（推荐）：用 sqlite3 的在线备份命令，不停服也能拿到一致快照
sqlite3 ./data/charginghub.db ".backup './data/charginghub-$(date +%F).db'"

# 方式二：停容器后整目录复制（.db + .db-wal + .db-shm 三个文件都要带上）
docker compose down
cp -a ./data ./data-backup-$(date +%F)
docker compose up -d
```

升级时若涉及数据库结构变更（新增列/改约束），程序启动会自动执行迁移，
迁移前建议先按上面的方式备份一份。

> 私有仓库的 GHCR 镜像需要先 `echo <PAT> | docker login ghcr.io -u jshmcz --password-stdin`，PAT 需 `read:packages` 权限。

## 目录说明

- `cmd/server`：程序入口
- `internal/app`：业务 API、钱包、预约、订单、结算、SMTP、认证
- `internal/device`：TCP 设备网关与协议解析
- `docker/entrypoint.sh`：容器启动入口（修正数据目录属主后降权到非 root 运行）
- `web/admin`：PC 管理端
- `web/mobile`：手机 H5 端
- `docs/API.md`：HTTP 接口契约（含报表与导出接口）
- `docs/DEVICE_PROTOCOL.md`：设备协议说明

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | HTTP 端口 |
| `DEVICE_PORT` | `35447` | 设备 TCP 端口 |
| `DB_PATH` | `data/charginghub.db` | SQLite 数据库路径 |
| `DB_DIR` | `/app/data` | 容器内数据目录。启动脚本会把它 chown 成 10001:10001 后再降权运行 |
| `SECRET_KEY` | 无（必填） | 用于加密 SMTP 密码。**未设置、仍是占位值或短于 16 位时程序直接启动失败**，避免带着弱密钥上线。本地开发可用 `ALLOW_INSECURE_SECRET=true` 临时跳过 |
| `ADMIN_INITIAL_PASSWORD` | 随机生成 | 首次启动创建超管账号时的初始口令。未设置时程序生成随机口令并打印到启动日志（只出现一次），请及时登录修改。**口令须满足强度要求（至少 8 位 + 至少两类字符 + 非常见弱口令），不达标时程序直接拒绝启动** |
| `CORS_ORIGIN` | 空（不限制） | 允许跨域的来源，逗号分隔。留空表示不额外限制 |
| `ALLOW_INSECURE_SECRET` | `false` | 仅本地开发用：允许使用弱 `SECRET_KEY` 启动 |
| `CHARGE_STALE_MINUTES` | `30` | 充电订单「无遥测上报」的看门狗时限（分钟）。超时即判定充电异常结束，订单转待结算、释放枪、释放预扣。同时也是「用户手动停止后等待桩端 0x3B 补报终值」的窗口：超时仍未到达则按最后一次遥测电量结算 |
| `LOGIN_MAX_ACCOUNT_FAILS` | `5` | 单个登录名连续失败多少次后锁定该登录名（分钟级封禁，防止针对已知账号的定向爆破） |
| `LOGIN_MAX_IP_FAILS` | `20` | 同一来源 IP 失败多少次后锁定该 IP（防止一个 IP 换着账号批量试口令）。设 `0` 关闭该维度 |
| `LOGIN_LOCK_MINUTES` | `15` | 账号/IP 被锁定后的持续时长（分钟） |
| `LOGIN_FAIL_WINDOW_MINUTES` | `15` | 登录失败计数的统计窗口（分钟）。距上次失败超过该窗口，计数归零重新计算 |
| `TRUST_PROXY` | `false` | 是否采信 `X-Forwarded-For` / `X-Real-IP`。**默认关闭**（该头可被客户端伪造，采信等于让攻击者随意切换来源绕过 IP 限流）；仅在确认部署于 Nginx 等反代之后时才开启 |
| `STATIC_DIR` | `web/admin/dist` | PC 前端静态目录 |
| `MOBILE_DIR` | `web/mobile/dist` | 手机 H5 静态目录 |