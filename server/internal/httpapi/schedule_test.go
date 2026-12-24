package httpapi

import (
	"strings"
	"testing"
	"time"
)

func loc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("系统缺少时区数据 %s: %v", name, err)
	}
	return l
}

func TestNextRunBasics(t *testing.T) {
	sh := loc(t, "Asia/Shanghai")
	d := func(y int, m time.Month, day, h, min int, l *time.Location) time.Time {
		return time.Date(y, m, day, h, min, 0, 0, l)
	}
	cases := []struct {
		name string
		sc   Schedule
		from time.Time
		want time.Time
	}{
		{"每日：今天还没到", Schedule{Kind: "daily", Time: "08:00", Tz: "Asia/Shanghai"}, d(2026, 3, 10, 7, 59, sh), d(2026, 3, 10, 8, 0, sh)},
		{"每日：恰好等于则取明天（严格晚于）", Schedule{Kind: "daily", Time: "08:00", Tz: "Asia/Shanghai"}, d(2026, 3, 10, 8, 0, sh), d(2026, 3, 11, 8, 0, sh)},
		{"每日：已过则取明天", Schedule{Kind: "daily", Time: "08:00", Tz: "Asia/Shanghai"}, d(2026, 3, 10, 23, 0, sh), d(2026, 3, 11, 8, 0, sh)},
		{"每日：跨月跨年", Schedule{Kind: "daily", Time: "00:30", Tz: "UTC"}, d(2026, 12, 31, 12, 0, time.UTC), d(2027, 1, 1, 0, 30, time.UTC)},
		{"默认时区为 UTC", Schedule{Kind: "daily", Time: "10:00"}, d(2026, 3, 10, 9, 0, time.UTC), d(2026, 3, 10, 10, 0, time.UTC)},
		{"时区换算：UTC 的 00:30 已是上海 08:30", Schedule{Kind: "daily", Time: "08:00", Tz: "Asia/Shanghai"}, d(2026, 3, 10, 0, 30, time.UTC), d(2026, 3, 11, 8, 0, sh)},
		{"每小时：本小时还没到", Schedule{Kind: "hourly", Time: "00:15", Tz: "UTC"}, d(2026, 3, 10, 9, 10, time.UTC), d(2026, 3, 10, 9, 15, time.UTC)},
		{"每小时：本小时已过", Schedule{Kind: "hourly", Time: "00:15", Tz: "UTC"}, d(2026, 3, 10, 9, 15, time.UTC), d(2026, 3, 10, 10, 15, time.UTC)},
		{"每小时：跨天", Schedule{Kind: "hourly", Time: "00:00", Tz: "UTC"}, d(2026, 3, 10, 23, 30, time.UTC), d(2026, 3, 11, 0, 0, time.UTC)},
		{"每小时：只用分钟，小时部分被忽略", Schedule{Kind: "hourly", Time: "17:45", Tz: "UTC"}, d(2026, 3, 10, 9, 10, time.UTC), d(2026, 3, 10, 9, 45, time.UTC)},
		// 2026-03-13 是周五
		{"工作日：周五晚到下周一", Schedule{Kind: "weekdays", Time: "09:00", Tz: "Asia/Shanghai"}, d(2026, 3, 13, 20, 0, sh), d(2026, 3, 16, 9, 0, sh)},
		{"工作日：周六到周一", Schedule{Kind: "weekdays", Time: "09:00", Tz: "Asia/Shanghai"}, d(2026, 3, 14, 10, 0, sh), d(2026, 3, 16, 9, 0, sh)},
		{"工作日：周一早上当天", Schedule{Kind: "weekdays", Time: "09:00", Tz: "Asia/Shanghai"}, d(2026, 3, 16, 8, 0, sh), d(2026, 3, 16, 9, 0, sh)},
		{"每周日（0）：从周五起", Schedule{Kind: "weekly", Time: "20:00", Dow: intp(0), Tz: "Asia/Shanghai"}, d(2026, 3, 13, 12, 0, sh), d(2026, 3, 15, 20, 0, sh)},
		{"每周日：当天已过则下周", Schedule{Kind: "weekly", Time: "20:00", Dow: intp(0), Tz: "Asia/Shanghai"}, d(2026, 3, 15, 20, 1, sh), d(2026, 3, 22, 20, 0, sh)},
		{"每周六（6）", Schedule{Kind: "weekly", Time: "06:00", Dow: intp(6), Tz: "UTC"}, d(2026, 3, 13, 12, 0, time.UTC), d(2026, 3, 14, 6, 0, time.UTC)},
		{"每周：跨年", Schedule{Kind: "weekly", Time: "09:00", Dow: intp(1), Tz: "UTC"}, d(2026, 12, 29, 9, 0, time.UTC), d(2027, 1, 4, 9, 0, time.UTC)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := nextRun(c.sc, c.from)
			if !got.Equal(c.want) {
				t.Fatalf("nextRun = %v，期望 %v", got, c.want)
			}
		})
	}
}

// 本地日期与星期按计划所在时区而不是 UTC：UTC 周日 20:00 在上海已是周一 04:00。
func TestNextRunWeekdayUsesScheduleZone(t *testing.T) {
	sh := loc(t, "Asia/Shanghai")
	sc := Schedule{Kind: "weekly", Time: "04:30", Dow: intp(1), Tz: "Asia/Shanghai"} // 上海周一 04:30
	from := time.Date(2026, 3, 15, 20, 0, 0, 0, time.UTC)                            // UTC 周日 20:00 = 上海周一 04:00
	want := time.Date(2026, 3, 16, 4, 30, 0, 0, sh)
	if got := nextRun(sc, from); !got.Equal(want) {
		t.Fatalf("nextRun = %v，期望 %v", got, want)
	}
}

func TestNextRunDST(t *testing.T) {
	ny := loc(t, "America/New_York")
	// 2026-03-08 美国夏令时开始：02:00 直接跳到 03:00，不存在 02:30
	sc := Schedule{Kind: "daily", Time: "02:30", Tz: "America/New_York"}
	from := time.Date(2026, 3, 7, 12, 0, 0, 0, ny)
	n1 := nextRun(sc, from)
	if n1.In(ny).Day() != 8 {
		t.Fatalf("跳过的时刻应落在当天，得到 %v", n1.In(ny))
	}
	if n1.In(ny).Hour() != 3 { // 02:30 不存在，顺延到 03:30
		t.Fatalf("不存在的时刻应顺延到跳变之后，得到 %v", n1.In(ny))
	}
	n2 := nextRun(sc, n1)
	if got := n2.In(ny); got.Day() != 9 || got.Hour() != 2 || got.Minute() != 30 {
		t.Fatalf("次日应恢复为 02:30，得到 %v", got)
	}
	if !n2.After(n1) {
		t.Fatal("下一次必须晚于上一次")
	}

	// 夏令时结束（2026-11-01）：01:30 出现两次，只触发一次
	sc = Schedule{Kind: "daily", Time: "01:30", Tz: "America/New_York"}
	from = time.Date(2026, 10, 31, 12, 0, 0, 0, ny)
	a := nextRun(sc, from)
	if a.In(ny).Day() != 1 || a.In(ny).Hour() != 1 || a.In(ny).Minute() != 30 {
		t.Fatalf("得到 %v", a.In(ny))
	}
	b := nextRun(sc, a)
	if b.In(ny).Day() != 2 || b.In(ny).Hour() != 1 {
		t.Fatalf("同一天的重复时刻不应再触发一次，得到 %v", b.In(ny))
	}

	// 每小时在夏令时切换日依然每小时一次（绝对时间间隔 1 小时）
	h := Schedule{Kind: "hourly", Time: "00:10", Tz: "America/New_York"}
	cur := time.Date(2026, 3, 8, 0, 0, 0, 0, ny)
	for i := 0; i < 6; i++ {
		nx := nextRun(h, cur)
		if nx.Sub(cur) > time.Hour || !nx.After(cur) {
			t.Fatalf("每小时间隔异常：%v → %v", cur, nx)
		}
		cur = nx
	}

	// 欧洲：2026-03-29 英国夏令时开始，01:00–02:00 不存在
	lon := loc(t, "Europe/London")
	sc = Schedule{Kind: "daily", Time: "01:30", Tz: "Europe/London"}
	x := nextRun(sc, time.Date(2026, 3, 28, 12, 0, 0, 0, lon))
	if g := x.In(lon); g.Day() != 29 || g.Hour() != 2 {
		t.Fatalf("伦敦应顺延到 02:30，得到 %v", g)
	}
	if y := nextRun(sc, x).In(lon); y.Day() != 30 || y.Hour() != 1 || y.Minute() != 30 {
		t.Fatalf("次日应为 01:30，得到 %v", y)
	}
}

// 半小时时区：每小时的“分钟”按本地时间。
func TestNextRunHalfHourZone(t *testing.T) {
	kol := loc(t, "Asia/Kolkata") // UTC+5:30
	sc := Schedule{Kind: "hourly", Time: "00:10", Tz: "Asia/Kolkata"}
	from := time.Date(2026, 3, 10, 6, 0, 0, 0, time.UTC) // 本地 11:30
	want := time.Date(2026, 3, 10, 12, 10, 0, 0, kol)
	if got := nextRun(sc, from); !got.Equal(want) {
		t.Fatalf("nextRun = %v，期望 %v", got.In(kol), want)
	}
}

func TestNormalizeSchedule(t *testing.T) {
	bad := []Schedule{
		{Kind: "monthly", Time: "08:00"},
		{Kind: "daily", Time: "8:00"},
		{Kind: "daily", Time: "25:00"},
		{Kind: "daily", Time: "08:60"},
		{Kind: "daily", Time: ""},
		{Kind: "daily", Time: "08:00", Tz: "Mars/Base"},
		{Kind: "daily", Time: "08:00", Tz: "Local"},
		{Kind: "weekly", Time: "08:00"},
		{Kind: "weekly", Time: "08:00", Dow: intp(7)},
		{Kind: "weekly", Time: "08:00", Dow: intp(-1)},
	}
	for _, sc := range bad {
		if _, err := normalizeSchedule(sc); err == nil {
			t.Errorf("应拒绝 %+v", sc)
		}
		if got := nextRun(sc, time.Now()); !got.IsZero() {
			t.Errorf("无效计划的 nextRun 应为零值：%+v", sc)
		}
	}
	sc, err := normalizeSchedule(Schedule{Kind: "daily", Time: "08:00", Dow: intp(3)})
	if err != nil || sc.Tz != "UTC" || sc.Dow != nil {
		t.Fatalf("应补全 UTC 并丢弃无关的 dow: %+v %v", sc, err)
	}
	if _, err := normalizeSchedule(Schedule{Kind: "hourly"}); err != nil {
		t.Fatalf("hourly 可以省略 time: %v", err)
	}
	if _, err := normalizeSchedule(Schedule{Kind: "daily", Time: "08:00", Tz: "Asia/Shanghai"}); err != nil {
		t.Fatal(err)
	}
	_, err = normalizeSchedule(Schedule{Kind: "daily", Time: "08:00", Tz: "Mars/Base"})
	if err == nil || !strings.Contains(err.Error(), "时区") {
		t.Fatalf("错误信息应指出时区: %v", err)
	}
}

func TestHTMLToText(t *testing.T) {
	title, text := htmlToText(`<html><head><title> 猫 &amp; 狗 </title><style>p{color:red}</style><script>var x="<b>no</b>";</script></head>
	<body><!-- 注释 --><h1>标题</h1><p>第一段   有  空格</p><p>第二段&nbsp;&lt;ok&gt;</p><SCRIPT type="x">alert(1)</SCRIPT><ul><li>甲</li><li>乙</li></ul></body></html>`)
	if title != "猫 & 狗" {
		t.Fatalf("title = %q", title)
	}
	for _, bad := range []string{"alert", "color:red", "<b>", "注释", "<p>"} {
		if strings.Contains(text, bad) {
			t.Fatalf("正文不应包含 %q: %q", bad, text)
		}
	}
	for _, want := range []string{"标题", "第一段 有 空格", "<ok>", "甲", "乙"} {
		if !strings.Contains(text, want) {
			t.Fatalf("正文缺少 %q: %q", want, text)
		}
	}
	if strings.Contains(text, "  ") || strings.Contains(text, "\n\n\n") {
		t.Fatalf("空白应被压缩: %q", text)
	}
}
