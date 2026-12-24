package httpapi

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule 是定时任务的计划：
//
//	{"kind":"hourly|daily|weekdays|weekly","time":"HH:MM","dow":0-6,"tz":"Asia/Shanghai"}
//
// hourly 只用 time 的分钟；dow 仅 weekly 使用（0=周日）；tz 缺省为 UTC。
type Schedule struct {
	Kind string `json:"kind"`
	Time string `json:"time"`
	Dow  *int   `json:"dow,omitempty"`
	Tz   string `json:"tz"`
}

func (sc Schedule) clock() (h, m int, err error) {
	if sc.Time == "" && sc.Kind == "hourly" {
		return 0, 0, nil
	}
	hs, ms, ok := strings.Cut(sc.Time, ":")
	if !ok || len(hs) != 2 || len(ms) != 2 {
		return 0, 0, errors.New("time 必须是 HH:MM")
	}
	h, e1 := strconv.Atoi(hs)
	m, e2 := strconv.Atoi(ms)
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, errors.New("time 必须是 HH:MM（00:00–23:59）")
	}
	return h, m, nil
}

// normalizeSchedule 校验并补全默认值（tz 缺省 UTC）。
func normalizeSchedule(sc Schedule) (Schedule, error) {
	switch sc.Kind {
	case "hourly", "daily", "weekdays", "weekly":
	default:
		return sc, errors.New("kind 只能是 hourly、daily、weekdays 或 weekly")
	}
	if _, _, err := sc.clock(); err != nil {
		return sc, err
	}
	if sc.Tz == "" {
		sc.Tz = "UTC"
	}
	if _, err := time.LoadLocation(sc.Tz); err != nil || sc.Tz == "Local" {
		return sc, fmt.Errorf("tz 不是合法的 IANA 时区：%s", sc.Tz)
	}
	if sc.Kind == "weekly" {
		if sc.Dow == nil || *sc.Dow < 0 || *sc.Dow > 6 {
			return sc, errors.New("weekly 需要 dow（0=周日 … 6=周六）")
		}
	} else {
		sc.Dow = nil
	}
	return sc, nil
}

// nextRun 返回严格晚于 from 的下一次触发时刻；计划无效时返回零值。
// 按计划所在时区的“墙上时间”计算：夏令时跳过的时刻顺延到跳变之后，重复的时刻只触发一次。
func nextRun(sc Schedule, from time.Time) time.Time {
	sc, err := normalizeSchedule(sc)
	if err != nil {
		return time.Time{}
	}
	loc, _ := time.LoadLocation(sc.Tz)
	h, min, _ := sc.clock()
	local := from.In(loc)

	if sc.Kind == "hourly" {
		cand := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), min, 0, 0, loc)
		for !cand.After(from) {
			cand = cand.Add(time.Hour)
		}
		return cand
	}
	// 向后逐日找，最多一周多一天即可命中
	for i := 0; i < 9; i++ {
		cand := skipGap(time.Date(local.Year(), local.Month(), local.Day()+i, h, min, 0, 0, loc), h, min)
		if !cand.After(from) {
			continue
		}
		wd := cand.Weekday()
		switch sc.Kind {
		case "weekdays":
			if wd == time.Saturday || wd == time.Sunday {
				continue
			}
		case "weekly":
			if int(wd) != *sc.Dow {
				continue
			}
		}
		return cand
	}
	return time.Time{}
}

// skipGap 处理夏令时“春季跳变”：目标墙上时间不存在时，Go 会落在跳变之前（如 02:30 → 01:30），
// 这里把它顺延到跳变之后（03:30），这样当天仍然触发一次。
func skipGap(t time.Time, h, min int) time.Time {
	if t.Hour() == h && t.Minute() == min {
		return t
	}
	diff := (h*60 + min) - (t.Hour()*60 + t.Minute())
	if diff < 0 || diff > 180 {
		return t
	}
	return t.Add(time.Duration(diff) * time.Minute)
}
