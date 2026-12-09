#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""端到端冒烟：模拟云快充 V1.6 桩端，跑通 桩登录→启机→遥测→交易→结算→报表 全链路。"""
import json, os, socket, struct, sys, time, urllib.request, urllib.error, threading

BASE = os.environ.get("SMOKE_BASE", "http://127.0.0.1:18080")
DEV = ("127.0.0.1", int(os.environ.get("SMOKE_DEVICE_PORT", "35448")))
# 空库首启时服务端会在日志里打印一次性超管口令，用 SMOKE_ADMIN_PWD 传入。
ADMIN_PWD = os.environ.get("SMOKE_ADMIN_PWD", "")
FAIL = []

def api(method, path, token=None, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return r.status, json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode())

def check(name, cond, extra=""):
    mark = "PASS" if cond else "FAIL"
    print(f"[{mark}] {name}" + (f"  {extra}" if extra else ""))
    if not cond:
        FAIL.append(name)

# ---------- 协议基础 ----------
def crc16(data):
    crc = 0xFFFF
    for b in data:
        crc ^= b
        for _ in range(8):
            crc = (crc >> 1) ^ 0xA001 if crc & 1 else crc >> 1
    return crc

def build(cmd, seq, body):
    out = bytearray([0x68, 4 + len(body)])
    out += struct.pack("<H", seq)
    out.append(0x00)
    out.append(cmd)
    out += body
    c = crc16(bytes(out[2:]))
    out += struct.pack("<H", c)
    return bytes(out)

def to_bcd(s, size):
    d = "".join(ch for ch in s if ch.isdigit())
    d = d[-size * 2:].rjust(size * 2, "0")
    # BCD 是「半字节打包」：十进制 44 -> 0x44，而不是 int("44")=0x2C。
    return bytes(((int(d[i * 2]) << 4) | int(d[i * 2 + 1])) for i in range(size))

def from_bcd(b):
    return "".join(f"{v >> 4}{v & 0x0F}" for v in b)

class Pile:
    def __init__(self, hostport):
        self.s = socket.create_connection(hostport, timeout=15)
        self.s.settimeout(15)
        self.seq = 0
        self.frames = []
        self.lock = threading.Lock()
        self.stop = False
        self.t = threading.Thread(target=self._reader, daemon=True)
        self.t.start()

    def _reader(self):
        buf = b""
        while not self.stop:
            try:
                chunk = self.s.recv(4096)
            except Exception:
                break
            if not chunk:
                break
            buf += chunk
            while True:
                if len(buf) < 2 or buf[0] != 0x68:
                    buf = b""
                    break
                ln = buf[1]
                if len(buf) < 2 + ln + 2:
                    break
                raw = buf[:2 + ln + 2]
                buf = buf[2 + ln + 2:]
                body = raw[6:-2]
                with self.lock:
                    self.frames.append({"cmd": raw[5], "seq": struct.unpack("<H", raw[2:4])[0], "body": body})

    def send(self, cmd, body, seq=None):
        if seq is None:
            self.seq += 1
            seq = self.seq
        self.s.sendall(build(cmd, seq, body))
        return seq

    def wait(self, cmd, timeout=15):
        end = time.time() + timeout
        while time.time() < end:
            with self.lock:
                for f in self.frames:
                    if f["cmd"] == cmd:
                        self.frames.remove(f)
                        return f
            time.sleep(0.05)
        return None

def bcd_gun(v):
    return bytes([((v // 10) << 4) | (v % 10)])

print("=" * 68)
print("ChargingHub 端到端冒烟测试（真实 TCP 桩端 + 真实 HTTP API）")
print("=" * 68)

# ---------- 1. 登录与造数 ----------
# 引导：用超管建租户 + 管理员 + 充电用户 + 充值，保证脚本可对空库独立运行。
if not ADMIN_PWD:
    print("[FATAL] 请用 SMOKE_ADMIN_PWD 传入空库首启时服务端日志中的一次性超管口令")
    sys.exit(2)
code, r = api("POST", "/api/login", body={"username": "admin", "password": ADMIN_PWD, "deviceId": "smoke-admin"})
if code != 200:
    print(f"[FATAL] 超管登录失败（口令 {ADMIN_PWD}）：{r}")
    sys.exit(2)
STOK = r["data"]["token"]

code, r = api("POST", "/api/tenants", STOK, {
    "name": "冒烟测试租户", "adminPhone": "13900000001", "adminPassword": "Test@123456", "regionCode": "440300"})
if code == 200:
    check("创建租户（含管理员）", r.get("code") == 0, str(r)[:100])
else:
    check("创建租户（已存在则跳过）", r.get("message", "").find("存在") >= 0, str(r)[:100])

code, r = api("POST", "/api/login", body={"username": "13900000001", "password": "Test@123456", "deviceId": "smoke-t1"})
check("租户管理员登录", code == 200 and r.get("code") == 0, str(r)[:80])
TT = r["data"]["token"]

code, r = api("POST", "/api/users", TT, {
    "phone": "13900000002", "password": "Test@123456", "name": "张三", "role": "user",
    "tenantId": 1, "confirmPhone": "13900000002"})
check("创建充电用户", code == 200 and r.get("code") == 0, str(r)[:100])
# 用户 id 从创建响应里取，不再硬编码 —— 否则库里已有同名用户时 id 会漂移，
# 后续充值/退款会打到别的用户身上，出现"结算后可立即退款"误报。
USER_ID = (r.get("data") or {}).get("id")
if not USER_ID:
    print(f"[FATAL] 未能取得充电用户 id：{r}")
    sys.exit(2)
print(f"       充电用户 id = {USER_ID}")

code, r = api("POST", "/api/wallet/recharge", TT, {
    "userId": USER_ID, "amountCents": 50000, "method": "cash", "voucherNo": "V001",
    "remark": "冒烟测试充值", "bizNo": "smoke-recharge-001"})
check("钱包充值 500 元", code == 200 and r.get("code") == 0, str(r)[:100])

code, r = api("POST", "/api/login", body={"username": "13900000002", "password": "Test@123456", "deviceId": "smoke-u1"})
check("充电用户登录", code == 200 and r.get("code") == 0, str(r)[:80])
UT = r["data"]["token"]

code, r = api("POST", "/api/stations", TT, {
    "tenantId": 1, "name": "冒烟场站", "address": "测试路 1 号", "areaCode": "440300", "areaName": "深圳市",
    "defaultStartTime": "00:00", "startThresholdCents": 0, "stopThresholdCents": 0, "warnThresholdCents": 0,
    "settlementTimeoutHours": 24, "priceCentsPerKwh": 100, "serviceFeeCentsPerKwh": 50,
    "lossPercent": 0, "tariffMode": "flat", "preAuthCents": 1000, "maxOverdraftCents": 0,
})
check("创建场站（含预扣/透支配置）", code == 200 and r.get("code") == 0, str(r)[:120])
ST = r["data"]["id"]

code, r = api("POST", "/api/piles", TT, {"tenantId": 1, "stationId": ST, "gunCount": 2})
check("创建充电桩（2 枪）", code == 200 and r.get("code") == 0, str(r)[:120])

code, r = api("GET", "/api/piles", TT)
piles = [p for p in r["data"] if p["stationId"] == ST]
check("读取桩号", code == 200 and len(piles) == 1, str(piles)[:160])
DEVNO = piles[0]["deviceNo"]
print(f"       桩号 deviceNo = {DEVNO}")

code, r = api("GET", "/api/guns", TT)
guns = [g for g in r["data"] if g["stationId"] == ST]
guns.sort(key=lambda g: g["gunNo"])
check("读取充电枪", code == 200 and len(guns) == 2, str(guns)[:200])
GUN = guns[0]
print(f"       枪 gunNo={GUN['gunNo']} gunId={GUN['id']} status={GUN.get('status')}")

# ---------- 2. 桩端上线 ----------
pile = Pile(DEV)
login_body = to_bcd(DEVNO, 7) + bytes([0x00, 0x02, 0x10]) + b"V1.6.0\x00\x00" + bytes([0x01]) + bytes(10) + bytes([0x00])
pile.send(0x01, login_body, seq=0)
f = pile.wait(0x02)
check("0x01 登录 → 0x02 应答", f is not None and f["body"][7] == 0x00, f"cmd={f['cmd'] if f else None}")
time.sleep(0.3)

code, r = api("GET", "/api/piles", TT)
p2 = [p for p in r["data"] if p["deviceNo"] == DEVNO][0]
check("桩状态置为 online", p2["status"] == "online", f"status={p2['status']}")

# ---------- 3. 启机 ----------
code, r = api("GET", "/api/my/wallet", UT)
wal = r["data"]
bal_before = wal["balanceCents"]
frozen_before = wal.get("frozenCents", 0)
print(f"       启机前钱包：balance={bal_before} frozen={frozen_before} available={wal.get('availableCents')}")

code, r = api("POST", "/api/charge/start", UT, {"stationId": ST, "gunId": GUN["id"]})
check("启动充电（0x34 指令下发）", code == 200 and r.get("code") == 0, str(r)[:160])
ORDER = r["data"]["id"]

f = pile.wait(0x34)
check("桩端收到 0x34 启机指令", f is not None, f"cmd={f['cmd'] if f else None}")
if f is None:
    print("无法继续，桩端未收到启机指令"); sys.exit(1)
flow_bcd = f["body"][0:16]
flow = from_bcd(flow_bcd)
check("流水号为 32 位", len(flow) == 32 and flow.isdigit(), f"flow={flow}")
check("0x33 指令携带桩号/枪号", from_bcd(f["body"][16:23])[-14:] == DEVNO[-14:] and f["body"][23] == GUN["gunNo"],
      f"pile={from_bcd(f['body'][16:23])} gun={f['body'][23]}")

code, r = api("GET", "/api/my/wallet", UT)
wal = r["data"]
check("启机后预扣冻结 1000 分", wal.get("frozenCents") == frozen_before + 1000,
      f"frozen={wal.get('frozenCents')} (前 {frozen_before})")
check("启机后可用余额 = 余额 - 冻结", wal.get("availableCents") == wal["balanceCents"] - wal["frozenCents"],
      f"available={wal.get('availableCents')}")

# 桩端回复 0x33：流水号(16) + 桩号(7) + 枪号(1) + 结果(1)=0x01成功 + 原因(1)
ack33 = flow_bcd + to_bcd(DEVNO, 7) + bcd_gun(GUN["gunNo"]) + bytes([0x01, 0x00])
pile.send(0x33, ack33)

time.sleep(0.3)
code, r = api("GET", "/api/orders", TT)
o = [x for x in r["data"] if x["id"] == ORDER][0]
check("订单状态 = charging", o["status"] == "charging", f"status={o['status']}")
check("订单已回填交易流水号", o.get("tradeNo") == flow, f"tradeNo={o.get('tradeNo')} want={flow}")

# ---------- 4. 遥测 0x13 ----------
tel = bytearray(60)
tel[0:16] = flow_bcd
tel[16:23] = to_bcd(DEVNO, 7)
tel[23] = bcd_gun(GUN["gunNo"])[0]
tel[24] = 0x01
tel[26] = 0x01
tel[27:29] = struct.pack("<H", 220)
tel[29:31] = struct.pack("<H", 16)
tel[40] = 80
tel[46:50] = struct.pack("<I", 60000)     # 6.0000 kWh -> 6000 Wh
tel[50:54] = struct.pack("<I", 60000)
tel[54:58] = struct.pack("<I", 0)
pile.send(0x13, bytes(tel))
time.sleep(0.6)
code, r = api("GET", "/api/orders", TT)
o = [x for x in r["data"] if x["id"] == ORDER][0]
check("0x13 遥测写入电量 6000 Wh", o["energyWh"] == 6000, f"energyWh={o['energyWh']}")

# ---------- 4b. 实时扣减：钱包随电量实时下降，用户端能看到「已花了多少」 ----------
#
# 实时扣减由调度器每 10 秒跑一轮触发，所以这里等一轮再验证。
# 这一步必须在 0x3B 之前：0x3B 到达后订单转 pending_settle，
# 实时扣费就不再处理它了（那一段由结算一次性算清）。
time.sleep(11)
code, r = api("GET", "/api/my/charging", UT)
chg = r["data"]
live_orders = chg.get("orders") or []
check("充电中订单实时金额 > 0",
      len(live_orders) == 1 and live_orders[0]["liveAmountCents"] > 0,
      str(live_orders)[:200])
code, r = api("GET", "/api/my/wallet", UT)
wal_rt = r["data"]
check("充电中余额已实时扣减", wal_rt["balanceCents"] < bal_before,
      f"balance={wal_rt['balanceCents']} (启机前 {bal_before})")
check("实时扣减后可用余额 = 余额 - 冻结",
      wal_rt["availableCents"] == wal_rt["balanceCents"] - wal_rt["frozenCents"],
      f"available={wal_rt['availableCents']}")
if live_orders:
    live_amt = live_orders[0]["liveAmountCents"]
    # 6000Wh × (100 + 50) 分/度 = 900 分
    check("实时金额与电量口径一致（6000Wh → 900 分）", live_amt == 900, f"live={live_amt}")

# ---------- 5. 交易 0x3B ----------
tx = bytearray(160)
tx[0:16] = flow_bcd
tx[16:23] = to_bcd(DEVNO, 7)
tx[23] = bcd_gun(GUN["gunNo"])[0]
tx[112:116] = struct.pack("<I", 123450)   # 表计总电量 12.345 kWh -> 12345 Wh
tx[116:120] = struct.pack("<I", 123450)
tx[120:124] = struct.pack("<I", 185175)   # 桩端金额 18.5175 元 (0.0001 元)
tx[141] = 0x01
tx[149] = 0x00
pile.send(0x3B, bytes(tx))
f = pile.wait(0x40)
check("0x3B 交易 → 0x40 回执", f is not None, f"cmd={f['cmd'] if f else None}")
if f:
    check("0x40 回执结果 = 0x00（上传成功）", f["body"][16] == 0x00, f"result=0x{f['body'][16]:02X}")
    check("0x40 回执携带原流水号", from_bcd(f["body"][0:16]) == flow)

time.sleep(0.6)
code, r = api("GET", "/api/orders", TT)
o = [x for x in r["data"] if x["id"] == ORDER][0]
check("订单电量更新为 12345 Wh", o["energyWh"] == 12345, f"energyWh={o['energyWh']}")
check("订单返回 gunId（H5 停止充电按钮依赖）", o.get("gunId") == GUN["id"],
      f"gunId={o.get('gunId')} want {GUN['id']}")

code, r = api("GET", "/api/guns", TT)
g2 = [g for g in r["data"] if g["id"] == GUN["id"]][0]
check("枪已释放为 idle（0x3B 同事务收口）", g2.get("status") == "idle", f"status={g2.get('status')}")

# ---------- 6. 结算（0x3B 确认终值后应自动结算，不需人工干预） ----------
#
# 早期实现要等 settlement_timeout_hours（默认 24 小时）才结算，
# 用户刚充完电钱不扣、预扣冻结额一直占着、退款也被「存在未闭合订单」挡住。
# 现在 0x3B 确认终值后，调度器下一轮即完成结算。
print("       等待调度器自动结算（最多 20 秒）…")
settled = False
for _ in range(20):
    time.sleep(1)
    code, r = api("GET", "/api/orders", TT)
    o = [x for x in r["data"] if x["id"] == ORDER][0]
    if o["status"] == "settled":
        settled = True
        break
check("0x3B 后自动结算（无需人工干预）", settled, f"status={o['status']}")
check("订单状态 = settled", o["status"] == "settled", f"status={o['status']}")
print(f"       订单金额：amount={o.get('amountCents')} 电费={o.get('energyFeeCents')} 服务费={o.get('serviceFeeCents')}")

code, r = api("GET", "/api/my/wallet", UT)
wal = r["data"]
check("结算后本单预扣已冲销", wal.get("frozenCents") == frozen_before,
      f"frozen={wal.get('frozenCents')} (本单前 {frozen_before})")
check("结算后余额已扣款", wal["balanceCents"] == bal_before - o["amountCents"],
      f"balance={wal['balanceCents']} (前 {bal_before} - {o['amountCents']})")
check("结算后可用余额 = 余额 - 冻结", wal.get("availableCents") == wal["balanceCents"] - wal["frozenCents"],
      f"available={wal.get('availableCents')} balance={wal['balanceCents']} frozen={wal['frozenCents']}")

# ---------- 6b. 结算后应可立即退款（早期被「存在未闭合订单」永久阻塞） ----------
code, r = api("POST", "/api/wallet/refund", TT, {
    "userId": USER_ID, "amountCents": 100, "method": "cash", "bizNo": "smoke-refund-after-settle"})
check("结算后可立即退款", code == 200 and r.get("code") == 0, str(r)[:160])

# ---------- 7. 报表 ----------
code, r = api("GET", "/api/dashboard/stats", TT)
d = r["data"]
check("概览：今日订单数 ≥ 1", d["today"]["orders"] >= 1, f"today={d['today']}")
check("概览：今日收入 > 0", d["today"]["revenueCents"] > 0, f"revenue={d['today']['revenueCents']}")
check("概览：冻结额与钱包一致", d["wallet"]["frozenCents"] == frozen_before, f"frozen={d['wallet']['frozenCents']}")
check("概览：在线桩数 ≥ 1", d["devices"]["online"] >= 1, f"devices={d['devices']}")
check("概览：趋势含今日数据", len(d["trend"]) >= 1, f"trend={len(d['trend'])}")

code, r = api("GET", "/api/reports/orders?groupBy=day", TT)
rows = r["data"]["rows"]
check("订单报表按天聚合有行", len(rows) >= 1, f"rows={rows}")
if rows:
    check("报表含金额", rows[0].get("amountCents", 0) > 0, str(rows[0]))

code, r = api("GET", "/api/reports/reconciliation", TT)
rec = r["data"]
check("资金对账有数据行", len(rec["rows"]) >= 1, f"rows={len(rec['rows'])}")
if rec["rows"]:
    row = rec["rows"][0]
    check("对账差额 = 0（账实相符）", row.get("diffCents") == 0, f"diff={row.get('diffCents')} row={row}")
    check("对账行含冻结列", "frozenCents" in row, str(row)[:200])

print("-" * 68)
if FAIL:
    print(f"冒烟结果：{len(FAIL)} 项失败 -> {FAIL}")
    sys.exit(1)
print("冒烟结果：全部通过 ✅")
