package agent

import (
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/types"
)

func TestMomentumStyleMarketBoundary(t *testing.T) {
	for _, tc := range []struct {
		rule, trend string
		vs          float64
		want        string
	}{
		{"weak", "bull", .01, "single"}, {"weak", "neutral_up", -.01, "single"},
		{"weak", "risk_off", .01, "multi"}, {"weak", "bear", 0, "multi"},
		{"weak-ma20", "neutral_up", -.01, "multi"}, {"weak-ma20", "neutral", 0, "single"},
		{"weak-ma20", "bear", .01, "multi"}, {"single", "risk_off", -.02, "single"}, {"multi", "bull", .02, "multi"},
	} {
		got, err := MomentumStyle(tc.rule, &types.RegimeAnalysis{Trend: tc.trend, PriceVsMA20: tc.vs})
		if err != nil || got != tc.want {
			t.Fatalf("%+v: got %q, err %v", tc, got, err)
		}
	}
	if _, err := MomentumStyle("weak-ma20", &types.RegimeAnalysis{Trend: "unknown"}); err == nil {
		t.Fatal("unknown market allowed")
	}
}

func TestStyleEntryConfirmationAndRetention(t *testing.T) {
	day := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
	leader := types.ScoredETF{ETF: types.ETF{Code: "B", History: []types.KLine{{Date: day.AddDate(0, 0, -1), Close: 1}, {Date: day, Close: 1.01}}}}
	held := types.ScoredETF{ETF: types.ETF{Code: "A"}, Action: "hold_only"}
	r := styleRanking{&types.ScreenerResult{Best: leader, Top5: []types.ScoredETF{leader, held}}, map[string]*types.RegimeAnalysis{"A": {Trend: "bull", PositionCap: 1}, "B": {Trend: "bull", PositionCap: .2}}}
	for _, tc := range []struct {
		previous, holding, target string
		cap                       float64
	}{
		{"B", "", "B", .2}, {"A", "", "", 0}, {"A", "A", "A", 1}, {"", "B", "B", .2},
	} {
		s := StyleSignal{SignalDate: "2026-07-02", PreviousLeader: tc.previous}
		s.decide(r, tc.holding)
		if s.Target != tc.target || s.Cap != tc.cap {
			t.Fatalf("%+v: %+v", tc, s)
		}
	}
	leader.ETF.History[1].Close = .99
	s := StyleSignal{SignalDate: "2026-07-02", PreviousLeader: "B"}
	s.decide(r, "")
	if s.Target != "" {
		t.Fatal("down day allowed a new entry")
	}
}
