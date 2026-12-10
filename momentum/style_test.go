package momentum

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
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
	risks := r.CandidateRisks(ctx, market, rows.Top5)
	agent.SelectRiskEligible(rows, risks, screen.TopN)
	st := &types.AgentState{MarketRegime: market, CandidateRegimes: risks, Screener: rows}
	q, err := agent.ConfirmDailyRanking(ctx, screen, r, "weak-ma20", st)
	if err != nil || *q != s || q.Target == "" || !q.AllowsBuy(q.Target) {
		t.Fatalf("纯量化和综合日报的入场依据不一致: %+v %+v %v", s, q, err)
	}
	old, err := snap.GetKLineAsOf("510300", 1, prev)
	if err != nil || len(old) != 1 || old[0].IsPartial || old[0].Close < 1 {
		t.Fatalf("invalid prior close: %v %v", old, err)
	}
}
