package netguard

import (
	"net/netip"
	"testing"
)

func TestIsBlockedStrict(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.1.1", "192.168.0.1", "172.20.0.1", "169.254.169.254", "0.0.0.0", "100.64.0.1", "::1", "::", "fe80::1", "fd12::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "64:ff9b::a00:1", "2002:c0a8:101::1", "::10.0.0.1", "192.0.2.5", "224.0.0.1", "255.255.255.255", "2001:db8::1"} {
		if !IsBlockedStrict(netip.MustParseAddr(s)) {
			t.Errorf("%s 应被拒绝", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "93.184.216.34", "1.1.1.1", "2606:4700:4700::1111", "64:ff9b::808:808", "2002:808:808::1"} {
		if IsBlockedStrict(netip.MustParseAddr(s)) {
			t.Errorf("%s 不应被拒绝", s)
		}
	}
}
