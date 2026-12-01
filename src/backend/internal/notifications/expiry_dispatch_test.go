package notifications

import (
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/dedupkey"
)

func TestExpiryCalendarAndRetry(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	after := before.AddDate(0, 0, 1)
	if days := calendarDay(after, loc).Sub(calendarDay(before, loc)).Hours() / 24; days != 1 {
		t.Fatalf("夏令時間切換應相隔一日，得到 %v", days)
	}
	const ip, date = "192.0.2.1", "2026-03-09"
	key := dedupkey.Expiry(ip, date, 1)
	for _, tt := range []struct {
		label string
		state expiryState
		want  int
	}{{"先補失敗輪次", expiryState{}, 1}, {"結果待核對", expiryState{pending: true}, 0}, {"已寄可以進入到期輪", expiryState{notified: true}, 2}} {
		if got := dueRound(ip, date, 0, 14, 7, 4, map[string]expiryState{key: tt.state}); got != tt.want {
			t.Errorf("%s：得到 %d，預期 %d", tt.label, got, tt.want)
		}
	}
	if got := dueRound(ip, date, 14, 14, 7, 4, map[string]expiryState{key: {notified: true}}); got != 2 {
		t.Fatalf("跨過兩個排程區間仍應先補第二輪，得到 %d", got)
	}

}
