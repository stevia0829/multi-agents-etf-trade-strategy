package agent

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/indicator"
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
		decideStyle(&s, r, tc.holding)
		if s.Target != tc.target || s.Cap != tc.cap {
			t.Fatalf("%+v: %+v", tc, s)
		}
	}
	leader.ETF.History[1].Close = .99
	s := StyleSignal{SignalDate: "2026-07-02", PreviousLeader: "B"}
	decideStyle(&s, r, "")
	if s.Target != "" {
		t.Fatal("down day allowed a new entry")
	}
}

// 同一筛选器反复运行，验证 T 和 T-1 同时切换，并在大盘恢复时回到原评分。
func TestDailyScreenerUsesMarketWindowForBothScores(t *testing.T) {
	prices := make([]float64, 65)
	for i := range prices {
		prices[i] = 1 + .001*float64(i) + .006*math.Sin(float64(i)/5)
	}
	bars := regimeBars(prices)
	s := NewScreenerAgent(regimeTestSource{"512480": bars})
	for _, tc := range []struct {
		trend string
		vs    float64
		multi bool
	}{
		{"bull", .02, false}, {"neutral", -.01, true}, {"bear", .01, true},
		{"neutral", .01, false}, {"unknown", 0, false},
	} {
		scr, err := s.RunWithMomentumRule(context.Background(), "weak-ma20", &types.RegimeAnalysis{Trend: tc.trend, PriceVsMA20: tc.vs})
		if err != nil || len(scr.Top5) != 1 {
			t.Fatalf("%+v: result=%+v error=%v", tc, scr, err)
		}
		for offset, key := range []string{"Strategy3Score", "PrevStrategy3Score"} {
			input := bars[:len(bars)-offset]
			want, _, _ := indicator.MomentumScore(input, 21)
			if tc.multi {
				want, _, _ = indicator.MultiWindowMomentumScore(input, []int{10, 21, 40})
			}
			if got := scr.Best.Indicators[key]; math.Abs(got-want) > 1e-10 {
				t.Errorf("%+v: %s=%f, want %f", tc, key, got, want)
			}
		}
		if strings.Contains(scr.MomentumBasis, "10/21/40") != tc.multi {
			t.Errorf("排名说明与实际窗口不一致: %s", scr.MomentumBasis)
		}
	}
}
