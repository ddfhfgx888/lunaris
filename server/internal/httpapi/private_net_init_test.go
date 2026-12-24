package httpapi

import "github.com/lunaris-ai/lunaris/server/internal/gateway"

// 测试用的上游都在本机：默认允许内网地址，需要验证拒绝的用例自行关闭再恢复。
func init() { gateway.AllowPrivateNet(true) }
