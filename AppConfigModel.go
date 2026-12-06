// Package YOUR_PACKAGE_NAME 为占位包名，请在集成时替换为项目实际使用的包名。
package YOUR_PACKAGE_NAME

// AppConfigModel 统一配置数据模型。
//
// 以下 8 个字段均为 Boolean 功能开关，Go 类型统一为 bool，
// JSON 序列化时输出为 true / false。
type AppConfigModel struct {
	// GraduateLogin 研究生系统登录；默认值需由前端或配置后台进行灰度控制。
	GraduateLogin bool `json:"graduateLogin"`

	// CalendarSubscription 课表日历订阅；默认值需由前端或配置后台进行灰度控制。
	CalendarSubscription bool `json:"calendarSubscription"`

	// SchoolNavigation 校园网址导航；默认值需由前端或配置后台进行灰度控制。
	SchoolNavigation bool `json:"schoolNavigation"`

	// PaymentQrcode 校园卡付款码；默认值需由前端或配置后台进行灰度控制。
	PaymentQrcode bool `json:"paymentQrcode"`

	// PaymentTransactions 校园卡消费流水；默认值需由前端或配置后台进行灰度控制。
	PaymentTransactions bool `json:"paymentTransactions"`

	// ElectricityUsageHistory 用电历史与统计图表；默认值需由前端或配置后台进行灰度控制。
	ElectricityUsageHistory bool `json:"electricityUsageHistory"`

	// ElectricityRecharge 电费充值入口；默认值需由前端或配置后台进行灰度控制。
	ElectricityRecharge bool `json:"electricityRecharge"`

	// ElectricitySubscription 电费余额邮件提醒；默认值需由前端或配置后台进行灰度控制。
	ElectricitySubscription bool `json:"electricitySubscription"`
}
