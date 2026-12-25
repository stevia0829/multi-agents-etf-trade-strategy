package momentum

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
	"github.com/multi-agents-etf-trade-strategy/config"
	"github.com/multi-agents-etf-trade-strategy/types"
)

func TestStylePreviewFreezesMarketAtPreviousClose(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(zone)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	prev := day.AddDate(0, 0, -1).Add(15*time.Hour + 10*time.Minute)
	snap := styleSnapshot{bars: map[string][]types.KLine{}}
	for _, item := range agent.Strategy3Pool {
		rows := make([]types.KLine, 201)
		for i := range rows {
			close := math.Exp(.001 * float64(i))
			rows[i] = types.KLine{Date: day.AddDate(0, 0, i-200), Close: close, Open: close, Low: close, High: close, Volume: 100}
		}
		rows[200].IsPartial = true
		if item.Code == "510300" {
			rows[200].Close = .1
		}
		snap.bars[item.Code] = rows
	}
	s, err := agent.EvaluateStyleSignal(context.Background(), snap, "weak-ma20", day, time.Time{}, prev, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.MarketDate != prev.Format("2006-01-02") || s.MarketTrend != "bull" || s.Style != "single" {
		t.Fatalf("partial index quote contaminated the style decision: %+v", s)
	}
	ctx := context.Background()
	r := agent.NewRegimeAgent(snap)
	market, err := r.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	screen := agent.NewScreenerAgent(snap)
	screen.Rotation.Params.MinHistoryBars = 60
	rows, err := screen.RunWithMomentumRule(ctx, "weak-ma20", market)
	if err != nil {
		t.Fatal(err)
	}
	st := &types.AgentState{MarketRegime: market, Screener: rows}
	q, err := agent.ConfirmDailyRanking(ctx, screen, r, "weak-ma20", st)
	if err != nil || *q != s || q.Target == "" || !q.AllowsBuy(q.Target) {
		t.Fatalf("纯量化和综合日报的入场依据不一致: %+v %+v %v", s, q, err)
	}
	old, err := snap.GetKLineAsOf("510300", 1, prev)
	if err != nil || len(old) != 1 || old[0].IsPartial || old[0].Close < 1 {
		t.Fatalf("invalid prior close: %v %v", old, err)
	}
}

func TestConfirmationUsesRawLeadersBeforeTradingLimits(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	day := time.Date(2026, 12, 25, 14, 55, 0, 0, zone)
	prev := day.AddDate(0, 0, -1).Add(15 * time.Minute)
	snap := styleSnapshot{bars: make(map[string][]types.KLine)}
	for code, slope := range map[string]float64{"510300": -.004, "513120": .003, "513030": .002, "513100": .001} {
		for i := 0; i <= 200; i++ {
			price := math.Exp(slope * float64(i))
			date := time.Date(day.Year(), day.Month(), day.Day()+i-200, 0, 0, 0, 0, zone)
			snap.bars[code] = append(snap.bars[code], types.KLine{
				Date: date, Open: price, Close: price, High: price, Low: price, Volume: 100, IsPartial: i == 200,
			})
		}
	}
	hk := agent.PoolEntry{Code: "513120", Sector: "港股"}
	de := agent.PoolEntry{Code: "513030", Sector: "海外"}
	nas := agent.PoolEntry{Code: "513100", Sector: "海外"}
	for _, tc := range []struct {
		name         string
		prior, today agent.RotationPool
		confirmed    bool
		target, note string
	}{
		{"德国首次入选", agent.RotationPool{nas}, agent.RotationPool{de, nas}, false, "", "连续两日确认未满足"},
		{"德国连续第一", agent.RotationPool{de, nas}, agent.RotationPool{de, nas}, true, de.Code, "豁免沪深300交易限制"},
		{"昨日港股受限不能递补德国", agent.RotationPool{hk, de}, agent.RotationPool{de}, false, "", "连续两日确认未满足"},
		{"今日港股受限不能递补德国", agent.RotationPool{de}, agent.RotationPool{hk, de}, false, "", "连续两日确认未满足"},
		{"港股确认通过但最后被拦截", agent.RotationPool{hk, de}, agent.RotationPool{hk, de}, true, "", "沪深300风控限制"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := tc.today.EvaluateStyleSignal(ctx, snap, "weak-ma20", day, day, prev, "", tc.prior)
			if err != nil || q.MarketTrend != "risk_off" || q.Style != "multi" || q.PreviousLeader != tc.prior[0].Code ||
				q.Leader != tc.today[0].Code || q.EntryConfirmed != tc.confirmed || q.Target != tc.target ||
				q.AllowsBuy(de.Code) != (tc.target == de.Code) || !strings.Contains(q.Reason, tc.note) {
				t.Fatalf("量化信号不符 %+v %v", q, err)
			}
			if tc.target == "" && q.Cap != 0 || tc.target != "" && q.Cap != 1 {
				t.Fatalf("仓位上限不符 %+v", q)
			}
			r := agent.NewRegimeAgent(snap)
			r.AsOf = day
			s := agent.NewScreenerAgent(snap)
			s.AsOf, s.Rotation.Pool, s.PriorPool = day, tc.today, tc.prior
			s.Rotation.Params.MinHistoryBars = 60
			st := &types.AgentState{MarketRegime: r.MarketForScreening(ctx)}
			st.Screener, err = s.RunWithMomentumRule(ctx, "weak-ma20", st.MarketRegime)
			if err != nil {
				t.Fatal(err)
			}
			daily, err := agent.ConfirmDailyRanking(ctx, s, r, "weak-ma20", st)
			if err != nil || *daily != q || st.Screener.Best.ETF.Code != q.Leader || st.CandidateRegimes[de.Code].Trend != agent.TrendHS300Exempt {
				t.Fatalf("综合日报与量化信号不一致 %+v %+v %v", daily, q, err)
			}
		})
	}
}

func TestPoolChangeUsesLastTradingDaysPublishedRoster(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(zone)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	previous := day.AddDate(0, 0, -3)
	snap := styleSnapshot{bars: make(map[string][]types.KLine)}
	for code, slope := range map[string]float64{"510300": .001, "588000": .003} {
		for i := 0; i <= 200; i++ {
			date := previous.AddDate(0, 0, i-199)
			if i == 200 {
				date = day
			}
			v := math.Exp(slope * float64(i))
			snap.bars[code] = append(snap.bars[code], types.KLine{
				Date: date, Open: v, High: v, Low: v, Close: v, Volume: 100, IsPartial: i == 200,
			})
		}
	}
	old := config.ETFPool{Group: "A", ETFs: agent.RotationPool{{Code: "510300", Name: "沪深300", Sector: "宽基"}}}
	next := config.ETFPool{Group: "C", ETFs: agent.RotationPool{{Code: "588000", Name: "科创50", Sector: "宽基"}}}
	plans := []config.ETFPool{old, next}
	if got := snapshotCodes(plans, []string{"510300", "159851"}); !slices.Equal(got, []string{"510300", "588000", "159851"}) {
		t.Fatalf("代码未去重或漏掉池外持仓 %v", got)
	}
	if got := snapshotCodes(plans[1:], nil); !slices.Contains(got, "510300") {
		t.Fatal("不参与排名的沪深300仍需取价")
	}
	ctx := context.Background()
	dir := t.TempDir()
	if err := old.Save(historyPath(dir, previous.Format(time.DateOnly))); err != nil {
		t.Fatal(err)
	}
	live, err := evaluatePlans(ctx, snap, "weak-ma20", "", now, plans[1:], dir)
	if err != nil || len(live) != 1 || live[0].Signal.PreviousLeader != "510300" ||
		live[0].Signal.Leader != "588000" || live[0].Signal.EntryConfirmed {
		t.Fatalf("新入池标的错误获得两日确认 %v %v", live, err)
	}
	// 综合日报也必须用昨天的真实名单，同时只在今日池内排名。
	r := agent.NewRegimeAgent(snap)
	market, err := r.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	screen := agent.NewScreenerAgent(snap)
	screen.Rotation.Pool, screen.PriorPool = next.ETFs, old.ETFs
	screen.Rotation.Params.MinHistoryBars = 60
	top, err := screen.RunWithMomentumRule(ctx, "weak-ma20", market)
	if err != nil {
		t.Fatal(err)
	}
	q, err := agent.ConfirmDailyRanking(ctx, screen, r, "weak-ma20", &types.AgentState{MarketRegime: market, Screener: top})
	if err != nil || *q != live[0].Signal {
		t.Fatalf("两个正式入口的生效名单不一致 %+v %v", q, err)
	}
	trial, err := evaluatePlans(ctx, snap, "weak-ma20", "", now, plans, "")
	if err != nil || len(trial) != 2 || !trial[0].Signal.AllowsBuy("510300") || !trial[1].Signal.AllowsBuy("588000") {
		t.Fatalf("两日固定试验名单不正确 %v %v", trial, err)
	}
	if err := outputStylePreview(dir, "weak-ma20", now, plans, trial, nil, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(historyPath(dir, day.Format(time.DateOnly))); !os.IsNotExist(err) {
		t.Fatal("试验覆盖正式历史")
	}
	if err := outputStylePreview(dir, "weak-ma20", now, plans[1:], live, nil, false, false); err != nil {
		t.Fatal(err)
	}
	prior, err := priorLivePool(dir, day, next.ETFs)
	if err != nil || !slices.Equal(prior, next.ETFs) {
		t.Fatal("次日无法读取发布后的名单")
	}
}

func TestPoolTestIsolationAndFallback(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadComparison(dir); err == nil {
		t.Fatal("未完成的复核不能生成四组实时对照")
	}
	for _, group := range []string{"A", "B", "C", "D"} {
		p := config.ETFPool{Group: group, AsOf: "2026-12-18", ETFs: agent.Strategy3Pool}
		if err := p.Save(filepath.Join(dir, "pool-"+group+".json")); err != nil {
			t.Fatal(err)
		}
	}
	if plans, err := loadComparison(dir); err != nil || len(plans) != 4 {
		t.Fatalf("应能载入同日四组 %v", err)
	}
	if _, err := priorLivePool(dir, time.Now(), agent.Strategy3Pool); err != nil {
		t.Fatal(err)
	}
	prior, err := priorLivePool(dir, time.Now(), agent.Strategy3Pool[:2])
	if err != nil || prior == nil || len(prior) != 0 {
		t.Fatalf("缺少昨日名单时不得给新池补确认 %+v %v", prior, err)
	}
	if _, _, err := livePool(filepath.Join(dir, "missing.json"), dir, time.Now()); err == nil {
		t.Fatal("显式指定错误文件不能静默切换回正式池")
	}
}
