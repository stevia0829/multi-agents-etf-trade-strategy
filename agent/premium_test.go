package agent

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/datasource"
	"github.com/multi-agents-etf-trade-strategy/types"
)

func premiumHistoryBefore(day time.Time, recent, prior float64) []datasource.PremiumSample {
	var out []datasource.PremiumSample
	for i := 1; i <= 120; i++ {
		p := recent
		if i > 60 {
			p = prior
		}
		out = append(out, datasource.PremiumSample{Code: "513100", Date: day.AddDate(0, 0, -i).Format(time.DateOnly), Price: 1 + p, NAV: 1})
	}
	return out
}

func TestPremiumReferenceUsesOnlyPriorFundDates(t *testing.T) {
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	asOf := day.Format(time.DateOnly)
	h := premiumHistoryBefore(day, .012, .002)
	h = append(h, datasource.PremiumSample{Code: "513100", Date: asOf, Price: 12, IOPV: 1},
		datasource.PremiumSample{Code: "513100", Date: "2026-12-25", Price: 12, IOPV: 1},
		datasource.PremiumSample{Code: "513100", Date: h[0].Date, Price: 1.012, IOPV: 1})
	r := PremiumRuleFor("513100", "neutral", asOf, h)
	if math.Abs(r.Median60-.012) > 1e-10 || math.Abs(r.Median120-.007) > 1e-10 || math.Abs(r.Limit-.037) > 1e-10 || r.NAVCount != 119 || r.AsOf != "2026-12-23" {
		t.Fatalf("中位数、日期或实测优先级错误 %+v", r)
	}
	if r := PremiumRuleFor("513100", "bull", asOf, premiumHistoryBefore(day, .004, .02)); math.Abs(r.Limit-.034) > 1e-10 {
		t.Fatalf("近期回落应收紧 %+v", r)
	}
	if r := PremiumRuleFor("513100", "bull", asOf, premiumHistoryBefore(day, -.01, .02)); r.Limit != .03 {
		t.Fatalf("折价不应加分 %+v", r)
	}
	for _, bad := range []datasource.PremiumSample{{}, {Code: "159529", Date: h[119].Date, Price: 1.05, IOPV: 1}, {Code: "513100", Date: h[119].Date, Price: math.NaN(), IOPV: 1}, h[0]} {
		h[119] = bad
		if got := PremiumRuleFor("513100", "bull", asOf, h); got.Limit != .03 || got.Fallback == "" {
			t.Fatalf("不足 120 天仍放宽 %+v", got)
		}
	}
	if got := PremiumRuleFor("513100", "bull", asOf, premiumHistoryBefore(day.AddDate(0, 0, -11), .1, .1)); got.Limit != .03 || !strings.Contains(got.Fallback, "未更新") {
		t.Fatal(got)
	}
}

type premiumTestDS struct {
	mockDS
	q     datasource.RealtimeQuote
	calls int
}

func (ds *premiumTestDS) FetchRealtimeQuote(string) (datasource.RealtimeQuote, error) {
	ds.calls++
	return ds.q, nil
}

func TestPremiumScreeningUsesMarketAndPreservesRanking(t *testing.T) {
	now := time.Now()
	ds := &premiumTestDS{q: datasource.RealtimeQuote{Code: "513100", Time: now, Price: 1.04, IOPV: 1}}
	a := NewScreenerAgent(ds)
	a.Rotation.Pool = RotationPool{{Code: "513100", Name: "纳指ETF", Sector: "海外"}}
	a.PremiumHistory = premiumHistoryBefore(now, .2, .1)
	for _, trend := range []string{"bull", "neutral_up", "neutral", "bear", "risk_off", "unknown", "recovering", ""} {
		s, err := a.RunWithMomentumRule(context.Background(), "single", &types.RegimeAnalysis{Trend: trend})
		if err != nil || len(s.Top5) != 1 {
			t.Fatalf("排名缺失 %v %+v", err, s)
		}
		limit, mult := .03, .85
		if trend == "bull" || trend == "neutral_up" || trend == "neutral" {
			limit, mult = .045, .95
		}
		if PremiumLimit(s.Best) != limit || s.Best.Indicators["PremiumPenaltyMult"] != mult {
			t.Fatalf("trend=%q limit=%v mult=%v rule=%+v", trend, PremiumLimit(s.Best), s.Best.Indicators["PremiumPenaltyMult"], s.Best.PremiumRule)
		}
	}
	ds.q.Time = now.AddDate(0, 0, -1)
	s, err := a.RunWithMomentumRule(context.Background(), "single", &types.RegimeAnalysis{Trend: "bull"})
	if err != nil || PremiumLimit(s.Best) != .03 {
		t.Fatal("过期报价不应放宽")
	}
	// 标的报价与日线同时停在旧交易日，也不能对更新的大盘信号放宽。
	stale := types.ETF{Code: "513100", History: []types.KLine{{Date: ds.q.Time}}}
	if r := a.quotePremiumRule(stale, ds.q, &types.RegimeAnalysis{Trend: "bull", AsOfDate: now.Format(time.DateOnly)}, now); r.Limit != .03 {
		t.Fatal("标的旧行情被误用于新信号")
	}
	before := ds.calls
	a.AsOf = now
	s, err = a.RunWithMomentumRule(context.Background(), "single", &types.RegimeAnalysis{Trend: "bull"})
	if err != nil || ds.calls != before || s.Best.PremiumRule != nil || s.Best.ETF.IOPV != 0 {
		t.Fatal("历史复盘读取了实时溢价")
	}
}

func TestPremiumPenaltyDoesNotPromoteOrReorder(t *testing.T) {
	top := []types.ScoredETF{
		{ETF: types.ETF{Code: "510300", IOPV: 1, PremiumPct: .03}, Score: 100},
		{ETF: types.ETF{Code: "513520", IOPV: 1, PremiumPct: -.02}, Score: 90},
		{ETF: types.ETF{Code: "161226"}, Score: 89},
	}
	applyPremiumPenalty(top)
	if top[0].ETF.Code != "510300" || top[0].Score != 85 || top[1].Score != 90 || top[2].Score != 89 {
		t.Fatal("溢价修正改变排名或给折价加分")
	}
	if ETFPremiumRisk(top[2]) != "unknown" || !strings.Contains(PremiumNote(top[2]), "未执行") {
		t.Fatal("缺少 IOPV 被误判为平价")
	}
}

func TestPremiumCapAndFinalDecision(t *testing.T) {
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	rule := PremiumRuleFor("513100", "neutral", day.Format(time.DateOnly), premiumHistoryBefore(day, .02, .02))
	for _, tc := range []struct {
		code string
		pct  float64
		want string
	}{
		{"513100", .04, "buy"}, {"513100", (2.09 - 2.0) / 2, "hold"}, {"513100", .21, "hold"},
		{"159529", .03, "hold"}, {"510300", .04, "hold"}, {"000000", .03, "hold"}, {"000000", .015, "buy"}, {"000000", -.01, "strong_buy"},
	} {
		e := types.ScoredETF{ETF: types.ETF{Code: tc.code, IOPV: 1, PremiumPct: tc.pct}, PremiumRule: rule}
		if cap, _ := CapByETFPremium("strong_buy", e); cap != tc.want {
			t.Errorf("%+v 得到 %s", tc, cap)
		}
		for _, action := range []string{"avoid", "hold"} {
			if cap, _ := CapByETFPremium(action, e); cap != action {
				t.Fatalf("溢价改变了 %s", action)
			}
		}
	}
	for _, model := range []decisionTestLLM{{reply: `{"recommendation":"strong_buy","target_etf":{"premium_rule":{"limit":0.03}},"picks":[{"etf_code":"513100","recommendation":"strong_buy"}]}`}, {err: errors.New("offline")}} {
		for _, p := range []float64{.04, .045} {
			st := decisionTestState("bull")
			st.Quant = &types.StyleSignal{Target: "513100", Leader: "513100", PreviousLeader: "513100", EntryConfirmed: true, Cap: 1}
			e := &st.Screener.Top5[0]
			e.ETF.IOPV, e.ETF.PremiumPct, e.PremiumRule = 1, p, rule
			st.Screener.Best = *e
			dec, err := NewFinalAgent(model).Run(context.Background(), st)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(dec.DecisionNotes, " "), "4.50%") ||
				(p == .04 && (dec.Recommendation != "buy" || len(dec.Picks) != 1)) ||
				(p == .045 && (dec.Recommendation != "hold" || len(dec.Picks) != 0)) {
				t.Fatalf("%v %s %+v", p, dec.Recommendation, dec.DecisionNotes)
			}
		}
	}
}
