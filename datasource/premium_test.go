package datasource

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPremiumHistoryBootstrapAndDailyUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "premium-history.json")
	h, err := LoadPremiumHistory(path)
	if err != nil || len(h) != 120 || h[119].Date != "2026-12-18" {
		t.Fatal(len(h), err)
	}
	for i, s := range h {
		if _, ok := s.Premium(); !ok || s.Code != "513100" || s.IOPV != 0 || i > 0 && s.Date <= h[i-1].Date {
			t.Fatal(i, s)
		}
	}
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, exchangeZone)
	q := RealtimeQuote{Code: "513100", Price: 2.2, IOPV: 2, Time: now.Add(-18 * time.Hour)}
	for i := 0; i < 2; i++ {
		q.Price += .01
		if err := SavePremiumQuote(path, h, q, now); err != nil {
			t.Fatal(err)
		}
		h, err = LoadPremiumHistory(path)
		if err != nil || len(h) != 121 || h[120].Date != "2026-12-23" || h[120].Price != q.Price || h[120].IOPV != q.IOPV {
			t.Fatal(len(h), err)
		}
	}
	for _, bad := range []RealtimeQuote{
		{Code: q.Code, Time: q.Time, Price: q.Price},
		{Code: q.Code, Time: q.Time, Price: math.Inf(1), IOPV: q.IOPV},
		{Code: q.Code, Time: now, Price: q.Price, IOPV: q.IOPV},
		{Code: q.Code, Time: now.Add(6 * time.Hour), Price: q.Price, IOPV: q.IOPV},
		{Code: q.Code, Time: q.Time.AddDate(0, 0, -12), Price: q.Price, IOPV: q.IOPV},
	} {
		if err := SavePremiumQuote(path, h, bad, now); err == nil {
			t.Fatalf("错误归档 %+v", bad)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if h, err := LoadPremiumHistory(path); err == nil || h != nil {
		t.Fatal("缓存损坏仍启用历史")
	}
}
