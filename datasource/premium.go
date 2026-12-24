package datasource

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"
)

var exchangeZone = time.FixedZone("CST", 8*3600)

// 513100 启动样本取自东方财富截至 2026-12-18 的未复权收盘价和同日单位净值。
// 只估算过去的常态溢价，不填补当前报价。来源和回放见分品种回测报告。
//
//go:embed premium_513100.json
var premiumSeed []byte

// PremiumSample 区分盘中参考净值与事后单位净值。同日只保留一个观测。
type PremiumSample struct {
	Code  string  `json:"code"`
	Date  string  `json:"date"`
	Price float64 `json:"price"`
	IOPV  float64 `json:"iopv,omitempty"`
	NAV   float64 `json:"nav,omitempty"`
}

func (s PremiumSample) Premium() (float64, bool) {
	ref := s.IOPV
	if ref == 0 {
		ref = s.NAV
	}
	p := s.Price/ref - 1
	return p, s.Price > 0 && ref > 0 && !math.IsInf(ref, 0) && !math.IsNaN(p) && !math.IsInf(p, 0)
}

// LoadPremiumHistory 仅从本地读取。缓存损坏时由调用方降级，禁止用启动样本覆盖坏文件。
func LoadPremiumHistory(path string) ([]PremiumSample, error) {
	var seed, live []PremiumSample
	if err := json.Unmarshal(premiumSeed, &seed); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return seed, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &live); err != nil {
		return nil, err
	}
	return append(seed, live...), nil
}

// SavePremiumQuote 只归档尾盘或盘前取得的上次收盘报价。保留 121 日以便同日重跑时排除当天。
func SavePremiumQuote(path string, history []PremiumSample, q RealtimeQuote, now time.Time) error {
	t := q.Time.In(exchangeZone)
	row := PremiumSample{Code: q.Code, Date: t.Format(time.DateOnly), Price: q.Price, IOPV: q.IOPV}
	if _, ok := row.Premium(); !ok || q.IOPV <= 0 || q.Code == "" || t.After(now) || now.Sub(t) > 10*24*time.Hour ||
		t.Hour()*60+t.Minute() < 14*60+50 || t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return fmt.Errorf("无有效尾盘参考净值或时间，跳过归档")
	}
	byDay := make(map[string]PremiumSample)
	for _, s := range history {
		if s.Code == q.Code && s.IOPV > 0 {
			byDay[s.Date] = s
		}
	}
	byDay[row.Date] = row
	rows := make([]PremiumSample, 0, len(byDay))
	for _, s := range byDay {
		rows = append(rows, s)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Date < rows[j].Date })
	if len(rows) > 121 {
		rows = rows[len(rows)-121:]
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".premium-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(rows)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
