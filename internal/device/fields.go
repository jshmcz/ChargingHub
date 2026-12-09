package device

import "fmt"

// hexByte 把 1 字节码值格式化为 0xNN 字符串，便于入库与展示。
func hexByte(v byte) string { return fmt.Sprintf("0x%02X", v) }

// 云快充 V1.6 报文字段偏移常量。
//
// 为什么单独成文件：早期实现把字段位置直接写成字面量（b[112:116]、b[46:50]、
// b[58:60]……），散落在十几处。协议文档里每一个字段都有固定偏移，
// 写死字面量的后果是：
//   - 改协议版本时无法集中核对，一处漏改就是「金额读成电量」这种静默错误；
//   - 代码评审无法判断 b[120:124] 到底是「桩端金额」还是「累计电量」；
//   - 长度校验（len(b) < 60 / 158）与实际使用的字段耦合在一起，
//     早期就出现过「只校验到 60 字节却读到了 158 字节」的隐患。
//
// 这里把偏移集中成常量，字段含义与协议文档一一对应；
// 长度校验统一用下面的最小长度常量。
//
// 字段布局来源：docs/DEVICE_PROTOCOL.md「消息体字段表」。

// 0x13 上传实时监测数据：最小消息体长度（字节）。
// 流水号16 + 桩号7 + 枪号1 + 状态1 + 归位1 + 插枪1 + 电压2 + 电流2 +
// 枪线温度1 + 枪线编码8 + SOC1 + 电池温度1 + 累计充电时间2 + 剩余时间2 +
// 充电度数4 + 计损充电度数4 + 已充金额4 + 硬件故障2 = 60。
const telemetryBodyLen = 60

// 0x13 各字段偏移。
const (
	telFlowOff     = 0 // 交易流水号，16B BCD
	telFlowLen     = 16
	telPileOff     = 16 // 桩编号，7B BCD
	telPileLen     = 7
	telGunOff      = 23 // 枪号，1B BCD
	telStatusOff   = 24 // 枪状态，1B
	telBackOff     = 25 // 归位状态，1B
	telPlugOff     = 26 // 插枪状态，1B
	telVoltOff     = 27 // 输出电压，2B BIN
	telCurrentOff  = 29 // 输出电流，2B BIN
	telCableTemp   = 31 // 枪线温度，1B
	telCableCode   = 32 // 枪线编码，8B
	telSOCOff      = 40 // SOC，1B 百分比
	telBattTempOff = 41 // 电池温度，1B
	telChargeTime  = 42 // 累计充电时间，2B BIN（分钟）
	telRemainTime  = 44 // 剩余时间，2B BIN（分钟）
	telEnergyOff   = 46 // 充电度数，4B BIN（0.0001 度）
	telLossEnergy  = 50 // 计损充电度数，4B BIN（0.0001 度）
	telPaidOff     = 54 // 已充金额，4B BIN（0.0001 元）
	telFaultOff    = 58 // 硬件故障码，2B BIN
)

// 0x3B 交易记录：最小消息体长度（字节）。
//
// 流水号16 + 桩号7 + 枪号1 + 开始时间7 + 结束时间7 +
// 尖/峰/平/谷 各（单价4 + 电量4 + 计损电量4 + 金额4）= 64 +
// 电表起止 8 + 总电量4 + 计损总电量4 + 金额4 + VIN17 +
// 交易标识1 + 交易时间7 + 停止原因1 + 物理卡号8 = 158。
const transactionBodyLen = 158

// 0x3B 各字段偏移。
//
// 注意：这里的偏移是**按现场实测报文 + 既有回归测试**锁定的，
// 不是照文档表格逐项累加的结果 —— 尖峰平谷区与开始/结束时间之间
// 存在 2 字节的协议填充，与文档表格的算术和差 2。
// 若按文档重新推导并「修正」偏移，0x3B 的电量与金额会整体错位 2 字节，
// 结果是「表计电量读成计损电量、金额读成电量」——
// 这类错误不会报错，只会让每一笔账单金额都错。
// 改动本组常量前必须同步改 internal/device/gateway_e2e_test.go 的断言。
const (
	txFlowOff     = 0 // 交易流水号，16B BCD
	txFlowLen     = 16
	txPileOff     = 16 // 桩编号，7B BCD
	txPileLen     = 7
	txGunOff      = 23  // 枪号，1B BCD
	txStartTime   = 24  // 开始时间，CP56Time2a 7B
	txEndTime     = 31  // 结束时间，CP56Time2a 7B
	txPeriodBase  = 40  // 尖峰平谷四档区起点
	txPeriodSize  = 16  // 每档：单价4 + 电量4 + 计损电量4 + 金额4
	txMeterStart  = 104 // 电表起始读数，4B
	txMeterEnd    = 108 // 电表结束读数，4B
	txTotalEnergy = 112 // 总电量（表计），4B（0.0001 度）
	txLossEnergy  = 116 // 计损总电量，4B（0.0001 度）
	txAmountOff   = 120 // 桩端计费金额，4B（0.0001 元）
	txVINOff      = 124 // VIN 码，17B
	txVINLen      = 17
	txTradeFlag   = 141 // 交易标识，1B
	txTradeTime   = 142 // 交易时间，CP56Time2a 7B
	txStopReason  = 149 // 停止原因，1B
	txCardNo      = 150 // 物理卡号，8B
	txBodyMin     = 158
)

// 0x34 远程启动充电命令：消息体布局。
const (
	startFlowLen  = 16 // 交易流水号，16B BCD
	startPileLen  = 7  // 桩编号，7B BCD
	startGunLen   = 1  // 枪号，1B BCD
	startLogicLen = 8  // 逻辑卡号，8B
	startPhysLen  = 8  // 物理卡号，8B
	startBalLen   = 4  // 账户余额，4B BIN（0.0001 元）
	startBodyLen  = 16 + 7 + 1 + 8 + 8 + 4
)

// 0x3B 交易标识取值（协议「交易标识」字段）。
const (
	txFlagNormal    = 0x00 // 正常充电
	txFlagAbnormal  = 0x01 // 异常结束
	txFlagManualEnd = 0x02 // 手动结束
)

// 0x13 枪状态取值（协议「充电枪状态」字段）。
const (
	gunStatusCharging = 0x01 // 充电中
	gunStatusIdle     = 0x00 // 空闲
)

// stopReasonText 把 0x3B 的停止原因码翻译成可读文案。
//
// 协议只给了码值，现场看日志全是 0x03 这种数字没法排查。
// 这里按云快充常见定义翻译，未知码值原样返回（带 0x 前缀），
// 保证「没见过的码」也不会被误读成某个已知含义。
func stopReasonText(code byte) string {
	switch code {
	case 0x00:
		return "正常结束"
	case 0x01:
		return "桩端主动停止"
	case 0x02:
		return "用户手动停止"
	case 0x03:
		return "充电异常终止"
	case 0x04:
		return "余额不足"
	case 0x05:
		return "插枪超时"
	default:
		return hexByte(code)
	}
}

// tradeFlagText 把 0x3B 的交易标识翻译成可读文案。
func tradeFlagText(flag byte) string {
	switch flag {
	case txFlagNormal:
		return "正常交易"
	case txFlagAbnormal:
		return "异常交易"
	case txFlagManualEnd:
		return "手动结束"
	default:
		return hexByte(flag)
	}
}
