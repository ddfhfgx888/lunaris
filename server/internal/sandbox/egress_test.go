package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 假 docker：记录每次调用；inspect 容器返回“不存在”，network inspect 的标签由 LABEL 决定。
func fakeDocker(t *testing.T, label string) (bin, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("需要 sh")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	bin = filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"  \"inspect -f\") exit 1;;\n" +
		"  \"network inspect\") echo '" + label + "'; exit 0;;\n" +
		"esac\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

const (
	tID = "11111111-1111-4111-8111-111111111111"
	tWS = "22222222-2222-4222-8222-222222222222"
)

func TestEnsureNetworkFailsClosedWithoutGuardLabel(t *testing.T) {
	bin, log := fakeDocker(t, "")
	d := &Docker{Bin: bin, DefaultImage: "img:1"}
	err := d.Ensure(context.Background(), Spec{ID: tID, Workspace: tWS, Network: true})
	if err == nil || !strings.Contains(err.Error(), "未就绪") {
		t.Fatalf("没有 guarded 标签应拒绝联网: %v", err)
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "run ") {
		t.Fatalf("不应创建容器: %s", b)
	}
}

func TestEnsureNetworkUsesGuardedNetworkAndPublicDNS(t *testing.T) {
	bin, log := fakeDocker(t, "guarded")
	d := &Docker{Bin: bin, DefaultImage: "img:1"}
	if err := d.Ensure(context.Background(), Spec{ID: tID, Workspace: tWS, Network: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	s := string(b)
	if !strings.Contains(s, "--network lunaris-egress") || !strings.Contains(s, "--dns 1.1.1.1") || strings.Contains(s, "--network bridge") {
		t.Fatalf("参数不对: %s", s)
	}
	// 自定义解析器替换默认值，镜像与命令仍在最后
	bin3, log3 := fakeDocker(t, "guarded")
	if err := (&Docker{Bin: bin3, DefaultImage: "img:1", DNS: []string{"223.5.5.5"}, DNSOverTCP: true}).Ensure(context.Background(), Spec{ID: tID, Workspace: tWS, Network: true}); err != nil {
		t.Fatal(err)
	}
	if b3, _ := os.ReadFile(log3); !strings.Contains(string(b3), "--dns 223.5.5.5 --dns-option use-vc img:1 sleep infinity") || strings.Contains(string(b3), "1.1.1.1") {
		t.Fatalf("自定义解析器: %s", b3)
	}
	// 关闭联网：仍是 none
	bin2, log2 := fakeDocker(t, "guarded")
	if err := (&Docker{Bin: bin2, DefaultImage: "img:1"}).Ensure(context.Background(), Spec{ID: tID, Workspace: tWS}); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(log2)
	if !strings.Contains(string(b2), "--network none") || strings.Contains(string(b2), "--dns") {
		t.Fatalf("不联网应为 none: %s", b2)
	}
}

func TestParseDNS(t *testing.T) {
	if got, err := ParseDNS("223.5.5.5, 119.29.29.29"); err != nil || strings.Join(got, "|") != "223.5.5.5|119.29.29.29" {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := ParseDNS(""); err != nil || got != nil {
		t.Fatalf("空值应使用默认: %v %v", got, err)
	}
	for _, s := range []string{"192.168.1.1", "127.0.0.53", "dns.example.com", "1.1.1.1;rm"} {
		if _, err := ParseDNS(s); err == nil {
			t.Errorf("应拒绝 %q", s)
		}
	}
}
