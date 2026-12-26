package httpapi

import (
	"context"
	"testing"
	"time"
)

func TestPersonalBoost(t *testing.T) {
	e := tSetup(t)
	e.plan(t, map[string]any{"name": "Free", "slug": "test-free", "tier": 0, "isDefault": true, "limit5hAmount": 2, "limit7dAmount": 10})
	tok, id := e.user(t, "boost@x.com")
	path := api5 + "/platform/users/" + id + "/quota-boost"
	grant := map[string]any{"five": 50, "seven": 10, "until": time.Now().Add(time.Hour)}
	if c, _ := e.call("PUT", path, tok, grant); c != 403 {
		t.Fatal(c)
	}
	for _, v := range []map[string]any{{"five": 501, "seven": 0, "until": time.Now().Add(time.Hour)}, {"five": 1, "seven": 0, "until": time.Now().Add(-time.Hour)}, {}} {
		if c, _ := e.call("PUT", path, e.admin, v); c != 400 {
			t.Fatal(c)
		}
	}
	check := func(a, b float64) {
		w := e.mePlan(tok)["windows"].(map[string]any)
		if w["fiveHour"].(map[string]any)["limitAmount"] != a || w["sevenDay"].(map[string]any)["limitAmount"] != b {
			t.Fatal(w)
		}
	}
	check(2, 10)
	for range 2 {
		if c, b := e.call("PUT", path, e.admin, grant); c != 200 {
			t.Fatalf("%d %s", c, b)
		}
		check(3, 11)
		c, b := e.call("GET", api5+"/platform/users", e.admin, nil)
		if c != 200 {
			t.Fatal(c)
		}
		found := false
		for _, row := range jsonOf[struct {
			Data []struct {
				ID      string
				Windows struct{ FiveHour, SevenDay struct{ LimitAmount float64 } }
			}
		}](b).Data {
			if row.ID == id {
				found = true
				if row.Windows.FiveHour.LimitAmount != 3 || row.Windows.SevenDay.LimitAmount != 11 {
					t.Fatal(row)
				}
			}
		}
		if !found {
			t.Fatal("missing admin list entry")
		}
	}
	if _, err := e.s.DB.Exec(context.Background(), "UPDATE users SET boost_until=now()-interval '1 minute' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(2, 10)
	if c, _ := e.call("PUT", path, e.admin, map[string]int{"five": 0, "seven": 0}); c != 200 {
		t.Fatal(c)
	}
}
