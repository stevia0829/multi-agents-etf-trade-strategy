package main

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/backtest"
	"github.com/multi-agents-etf-trade-strategy/types"
)

func TestStylePoolComposition(t *testing.T) {
	base := slices.Clone(agent.Strategy3Pool)
	for _, tc := range []struct {
		name   string
		size   int
		star50 bool
	}{
		{"base", 62, false}, {"star50", 63, true}, {"broad", 68, false},
		{"industry", 72, false}, {"a-share", 78, false}, {"a-share-star50", 79, true},
		{"watch80", 80, true},
	} {
		pool, err := stylePool(tc.name)
		if err != nil || len(pool) != tc.size || !slices.Equal(pool[:len(base)], base) {
			t.Fatalf("%s 候选数量或原池顺序有误，得到 %d 只，错误 %v", tc.name, len(pool), err)
		}
		seen := make(map[string]bool)
		for i, f := range pool {
			if seen[f.Code] || len(f.Code) != 6 || f.Sector == "" || f.Name == "" {
				t.Fatalf("%s 重复或缺少信息 %+v", tc.name, f)
			}
			seen[f.Code] = true
			if i >= len(base) && tc.name != "watch80" {
				if _, group := agent.RegimeBenchmark(types.ETF{Code: f.Code, Sector: f.Sector}); group != "A股" {
					t.Fatalf("%s 新增标的 %s 的风控分组为 %s", tc.name, f.Code, group)
				}
			}
		}
		if !seen["588080"] || seen["588000"] != tc.star50 {
			t.Fatalf("%s 科创50对照组划分有误", tc.name)
		}
		pool[0].Code = ""
		if !slices.Equal(base, agent.Strategy3Pool) {
			t.Fatal("修改回测池影响了日报原池")
		}
	}
	if _, err := stylePool("unknown"); err == nil {
		t.Fatal("未知候选池不能静默回退")
	}
}

func styleReplayData() (*historicalDataSource, time.Time) {
	ds := &historicalDataSource{data: make(map[string][]types.KLine)}
	end := time.Date(2025, 9, 12, 0, 0, 0, 0, time.UTC)
	for code, slope := range map[string]float64{"510300": .001, "588000": .003} {
		for i := 0; i <= 205; i++ {
			v := math.Exp(slope * float64(i))
			ds.data[code] = append(ds.data[code], types.KLine{
				Date: end.AddDate(0, 0, i-205), Open: v, High: v, Low: v, Close: v, Volume: 100,
			})
		}
	}
	return ds, end
}

func TestStyleReplayRanksSamePoolOnBothDays(t *testing.T) {
	ds, end := styleReplayData()
	for _, previous := range []bool{true, false} {
		for _, tc := range []struct{ pool, want string }{{"star50", "588000"}, {"base", "510300"}} {
			pool, err := stylePool(tc.pool)
			if err != nil {
				t.Fatal(err)
			}
			eng := backtest.NewEngine(ds)
			eng.Screener.Rotation.Pool = pool
			r, err := eng.RunStyleReplay(context.Background(), end.AddDate(0, 0, -3), end, "weak-ma20", previous)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.StyleSignals) != 3 || r.StyleSignals[0].EntryConfirmed || !r.StyleSignals[1].AllowsBuy(tc.want) {
				t.Fatalf("%s 两日确认有误 %+v", tc.pool, r.StyleSignals)
			}
			if r.Entries != 1 || len(r.Trades) != 1 || r.Trades[0].BestCode != tc.want || !r.Trades[0].EntryDate.Equal(end.AddDate(0, 0, -1)) {
				t.Fatalf("%s 次日开盘成交有误 %+v", tc.pool, r.Trades)
			}
		}
	}
}

func TestStyleReplayUsesPriorPoolOnSwitch(t *testing.T) {
	ds, end := styleReplayData()
	expanded, err := stylePool("star50")
	if err != nil {
		t.Fatal(err)
	}
	for _, previous := range []bool{true, false} {
		eng := backtest.NewEngine(ds)
		eng.StylePoolAt = func(date time.Time) agent.RotationPool {
			if date.Before(end.AddDate(0, 0, -2)) {
				return agent.Strategy3Pool
			}
			return expanded
		}
		r, err := eng.RunStyleReplay(context.Background(), end.AddDate(0, 0, -3), end, "weak-ma20", previous)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.StyleSignals) != 3 || r.StyleSignals[1].PreviousLeader != "510300" || r.StyleSignals[1].Leader != "588000" || r.StyleSignals[1].EntryConfirmed || !r.StyleSignals[2].AllowsBuy("588000") {
			t.Fatalf("新入池基金必须在实际入池后连续两日获选 %+v", r.StyleSignals)
		}
		if len(r.Trades) != 1 || !r.Trades[0].EntryDate.Equal(end) {
			t.Fatalf("两日确认后应在下一日开盘建仓 %+v", r.Trades)
		}
	}
}

func TestReviewCutoffInShanghai(t *testing.T) {
	for _, tc := range []struct{ now, want string }{
		{"2026-12-31T16:30:00Z", "2026-12-31"},
		{"2024-03-01T01:00:00Z", "2024-02-29"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.now)
		cutoff, err := reviewCutoff("last-month", now)
		if err != nil || rawDate(cutoff) != tc.want {
			t.Fatalf("月末错误 %v %v", cutoff, err)
		}
		if _, err := reviewCutoff(rawDate(cutoff.AddDate(0, 0, 1)), now); err == nil {
			t.Fatal("不能以未收盘的今日为截止日")
		}
	}
}

func TestReviewStaticGroups(t *testing.T) {
	all, err := stylePool("a-share-star50")
	if err != nil {
		t.Fatal(err)
	}
	b, c := uniqueIndex(agent.Strategy3Pool), uniqueIndex(all)
	if len(b) != 61 || len(c) != 77 || !slices.Equal(c[:len(b)], b) {
		t.Fatalf("去重组数量或顺序异常 B=%d C=%d", len(b), len(c))
	}
	for _, item := range c {
		if item.Code == "513300" || item.Code == "588000" {
			t.Fatalf("未按原顺序保留同指数代表 %s", item.Code)
		}
	}
}

func reviewSample(pool agent.RotationPool, start time.Time, n int) *reviewSnapshot {
	snap := &reviewSnapshot{Amounts: make(map[string]map[string]float64)}
	snap.Data = make(map[string][]types.KLine)
	snap.Days, snap.End = n, rawDate(start.AddDate(0, 0, n-1))
	for _, item := range pool {
		snap.Amounts[item.Code] = make(map[string]float64)
		for i := 0; i < n; i++ {
			day := start.AddDate(0, 0, i)
			snap.Data[item.Code] = append(snap.Data[item.Code], types.KLine{Date: day, Open: 1, Close: 1})
			snap.Amounts[item.Code][rawDate(day)] = 30_000_000
		}
	}
	return snap
}

func TestQuarterlySelectionUsesOnlyAvailableData(t *testing.T) {
	all := agent.RotationPool{{Code: "510300"}, {Code: "588080"}, {Code: "588000"}, {Code: "159378"}}
	anchor := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	snap := reviewSample(all, anchor.AddDate(0, 0, -119), 211)
	if got, _ := snap.selectPool(all, anchor.AddDate(0, 0, -1)); len(got) != 0 {
		t.Fatal("未满120根不能入池")
	}
	for i := 0; i < 30; i++ {
		snap.Amounts["159378"][rawDate(anchor.AddDate(0, 0, -i))] = 29_999_998
	}
	got, reasons := snap.selectPool(all, anchor)
	if !slices.Equal(got, all[:2]) || reasons["159378"].median != 29_999_999 || reasons["588000"].reason != "同指数保留 588080" {
		t.Fatalf("中位数、入池边界或平局规则错误 %v %+v", got, reasons)
	}
	for i := 1; i <= 91; i++ {
		snap.Amounts["588000"][rawDate(anchor.AddDate(0, 0, i))] = 40_000_000
	}
	schedule, rows, err := snap.quarterlyPools(all, anchor.AddDate(0, 0, 10))
	if err != nil || len(rows) != 3 || rows[1][1] != "2025-12-31" || rows[2][1] != "2026-03-31" ||
		!slices.Equal(schedule["2026Q1"], got) || !slices.Equal(schedule["2026Q2"], agent.RotationPool{all[0], all[2], all[3]}) {
		t.Fatalf("季度锚点或时点筛选错误 %v %v", rows, err)
	}
}

func TestReviewSnapshotRejectsPartialOrStaleData(t *testing.T) {
	all := agent.RotationPool{{Code: "510300"}, {Code: "588080"}}
	end := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	snap := reviewSample(all, end.AddDate(0, 0, -1059), 1060)
	path := filepath.Join(t.TempDir(), "history.json.gz")
	if err := writeReviewJSON(path, snap); err != nil {
		t.Fatal(err)
	}
	saved, err := loadReview(context.Background(), path, end, all, 1)
	if err != nil {
		t.Fatal(err)
	}
	if day, err := saved.validate(all, end); err != nil || !day.Equal(end) {
		t.Fatalf("完整快照不能离线复跑 %v %v", day, err)
	}
	if _, err := saved.validate(all, end.AddDate(0, 0, 1)); err == nil {
		t.Fatal("不能用过期快照替代最新数据")
	}
	delete(saved.Amounts["588080"], rawDate(end.AddDate(0, 0, -2)))
	if _, err := saved.validate(all, end); err == nil {
		t.Fatal("缺少一个交易日的实际成交额时应停止")
	}
}

func TestReviewMonthlyComparisonUsesPriorMonthEnd(t *testing.T) {
	root := t.TempDir()
	prior := filepath.Join(root, "2026-11-30")
	if err := os.Mkdir(prior, 0755); err != nil {
		t.Fatal(err)
	}
	header := []string{"code", "D_preview", "median_amount_60_CNY", "reason"}
	rows := [][]string{header, {"513100", "true", "40000000", "通过"}, {"513300", "false", "35000000", "同指数保留 513100"}}
	buf, err := reviewCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prior, "candidates.csv"), buf, 0644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "2026-12-18")
	cutoff, _ := time.Parse(time.DateOnly, "2026-12-18")
	same, err := comparePriorMonth(dir, cutoff, rows)
	if err != nil || !strings.Contains(same, "成分未变") {
		t.Fatalf("无变动也应给出基线 %q %v", same, err)
	}
	newRows := [][]string{header, {"513100", "false", "40000000", "同指数保留 513300"}, {"513300", "true", "45000000", "通过"}}
	changes, err := comparePriorMonth(dir, cutoff, newRows)
	if err != nil || !strings.Contains(changes, "新增 513300") || !strings.Contains(changes, "移出 513100") || !strings.Contains(changes, "35000000 → 45000000") {
		t.Fatalf("应报告代表切换及依据 %q %v", changes, err)
	}
}

func TestReviewDrawdownRecoveryFromLastHigh(t *testing.T) {
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	r := &backtest.Result{MaxDrawdown: .3, MaxDrawdownDate: start.AddDate(0, 0, 2)}
	for i, v := range []float64{1, 1, .7, .85, 1} {
		r.EquityCurve = append(r.EquityCurve, backtest.EquityPoint{Date: start.AddDate(0, 0, i), Equity: v})
	}
	if got := drawdownRecovery(r); got != "3" {
		t.Fatalf("应按最近高点计算，得到 %s", got)
	}
	r.EquityCurve = r.EquityCurve[:4]
	if got := drawdownRecovery(r); got != "未恢复" {
		t.Fatalf("尚未恢复的回撤不应计入已恢复期，得到 %s", got)
	}
}
