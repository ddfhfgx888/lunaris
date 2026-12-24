package gateway

// 测试用的上游都在本机：默认允许内网地址，需要验证拒绝的用例自行关闭再恢复。
func init() { AllowPrivateNet(true) }
