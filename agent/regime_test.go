package agent

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/indicator"
	"github.com/multi-agents-etf-trade-strategy/types"
)

type regimeTestSource map[string][]types.KLine

func (s regimeTestSource) ListAllETFs() ([]types.ETF, error) { return nil, nil }
func (s regimeTestSource) GetKLine(code string, days int) ([]types.KLine, error) {
	return s.GetKLineAsOf(code, days, time.Time{})
}
func (s regimeTestSource) GetKLineAsOf(code string, days int, at time.Time) ([]types.KLine, error) {
	data := s[code]
	if len(data) == 0 {
		return nil, fmt.Errorf("unavailable %s", code)
	}
	if len(data) > days {
		data = data[len(data)-days:]
	}
	return data, nil
}

func regimeBars(prices []float64) []types.KLine {
	start, _ := time.Parse("2006-01-02", "2025-01-01")
	bars := make([]types.KLine, len(prices))
	for i, p := range prices {
		bars[i] = types.KLine{Date: start.AddDate(0, 0, i), Open: p, High: p, Low: p, Close: p}
	}
	return bars
}

func TestRegimeCapPreservesMomentumStyleAndBuyPermission(t *testing.T) {
	for _, tc := range []struct {
		trend                        string
		price, ma20, ma60, ma120, dd float64
		score, cap                   float64
		style, buy                   string
	}{
		{"bull", 105, 103, 101, 100, .02, 85, 1, "single", "buy"},
		{"neutral_up", 102, 103, 101, 100, .03, 65, 1, "multi", "buy"},
		{"neutral", 100, 100, 100, 100, 0, 50, 1, "single", "buy"},
		{"neutral", 99, 102, 101, 100, .03, 50, 1, "multi", "buy"},
		{"bear", 98, 98, 99, 100, .079, 35, .4, "multi", "hold"},
		{"risk_off", 98, 98, 99, 100, .08, 22, 0, "multi", "avoid"},
	} {
		trend, score, cap := classifyRegime(tc.price, tc.ma20, tc.ma60, tc.ma120, tc.dd)
		r := &types.RegimeAnalysis{Trend: trend, PriceVsMA20: diffPct(tc.price, tc.ma20), PositionCap: cap}
		style, err := MomentumStyle("weak-ma20", r)
		buy := CapRecommendation("buy", r)
		if err != nil || trend != tc.trend || score != tc.score || cap != tc.cap || style != tc.style || buy != tc.buy {
			t.Errorf("预期 %+v，实际趋势 %s，评分 %g，上限 %g，动量 %s，买入许可 %s，错误 %v", tc, trend, score, cap, style, buy, err)
		}
	}
}

func TestRegimeBenchmarkKeepsEquitySectorsAndExistingHoldingsCorrect(t *testing.T) {
	for _, tc := range []struct{ code, sector, want string }{
		{"515220", "能源", "510300"}, {"159865", "农产品", "510300"},
		{"501018", "能源", "501018"}, {"159985", "农产品", "159985"},
		{"518850", "", "518850"}, {"159941", "", "159941"},
		{"511090", "债券", "511090"}, {"513520", "海外", "513520"},
		{"513130", "港股", "513130"}, {"999999", "未知", "510300"},
	} {
		got, _ := RegimeBenchmark(types.ETF{Code: tc.code, Sector: tc.sector})
		if got != tc.want {
			t.Errorf("%s: %s want %s", tc.code, got, tc.want)
		}
	}
}

func TestRecoveryOnlyChangesWeakRegimesAndConfirmsCloses(t *testing.T) {
	prices := make([]float64, 200)
	for i := range prices {
		switch {
		case i < 120:
			prices[i] = 130
		case i < 185:
			prices[i] = 110 - float64(i-120)*20/64
		default:
			prices[i] = 90 + float64(i-184)*.75
		}
	}
	bars := regimeBars(prices)
	seen20, seen40 := false, false
	for n := 186; n <= len(bars); n++ {
		legacy := analyzeRegime(bars[:n], "510300", "A股", RegimeLegacy)
		got := analyzeRegime(bars[:n], "510300", "A股", RegimeRecovery)
		if got.Trend == "recovering" {
			if legacy.Trend != "risk_off" && legacy.Trend != "bear" {
				t.Fatal("recovery changed a healthy regime")
			}
			if got.RecoveryDays < 3 || got.CurrentDrawDown60 >= .12 {
				t.Fatalf("unconfirmed recovery %+v", got)
			}
			seen20 = seen20 || got.PositionCap == .2
			seen40 = seen40 || got.PositionCap == .4
		}
	}
	if !seen20 || !seen40 {
		t.Fatalf("missing staged recovery: 20%%=%v 40%%=%v", seen20, seen40)
	}
	old := analyzeRegime(bars, "510300", "A股", RegimeAsset)
	if old.Trend != "risk_off" || old.PositionCap != 0 {
		t.Fatalf("recovery must remain opt-in %+v", old)
	}
	for _, kind := range []string{"bull", "neutral"} {
		for i := range prices {
			prices[i] = 100
			if kind == "bull" {
				prices[i] += float64(i) * .1
			}
		}
		b := regimeBars(prices)
		a, z := analyzeRegime(b, "x", "x", RegimeLegacy), analyzeRegime(b, "x", "x", RegimeRecovery)
		if a.Trend != z.Trend || a.Score != z.Score || a.PositionCap != z.PositionCap {
			t.Fatal("healthy regime changed")
		}
	}
	// 修复状态允许一次收盘跌回MA20，连续两次才退出。
	for step := 0; step < 2; step++ {
		price := indicator.MA(bars, 20) * .999
		last := bars[len(bars)-1].Date.AddDate(0, 0, 1)
		bars = append(bars, types.KLine{Date: last, Close: price})
		active, _, _ := recoveryState(bars[len(bars)-200:])
		if active != (step == 0) {
			t.Fatalf("exit confirmation step=%d active=%v", step, active)
		}
	}
}

func TestCompletedRegimeBarsExcludesPartialAndFutureKnowledge(t *testing.T) {
	china, _ := time.LoadLocation("Asia/Shanghai")
	d, _ := time.ParseInLocation("2006-01-02 15:04", "2025-01-03 09:30", china)
	bars := regimeBars([]float64{100, 101, 150})
	got, err := completedRegimeBars(bars, d)
	if err != nil || len(got) != 2 {
		t.Fatalf("preopen bars=%d error=%v", len(got), err)
	}
	bars[2].IsPartial = true
	got, err = completedRegimeBars(bars, d.Add(7*time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatal("partial close counted")
	}
	bars[2].IsPartial = false
	got, err = completedRegimeBars(bars, d.Add(7*time.Hour))
	if err != nil || len(got) != 3 {
		t.Fatal("completed close missing")
	}
	for _, bad := range [][]types.KLine{
		append(append([]types.KLine{}, bars...), types.KLine{Date: bars[2].Date.AddDate(0, 0, 1), Close: 100}),
		{bars[1], bars[0]},
		{{Date: bars[0].Date, Close: math.NaN()}},
	} {
		if _, err := completedRegimeBars(bad, d); err == nil {
			t.Fatal("invalid history accepted")
		}
	}
}

func TestAssetRegimeMissingHistoryAndStaleProxyFailClosed(t *testing.T) {
	prices := make([]float64, 200)
	for i := range prices {
		prices[i] = 130 - float64(i)*.2
	}
	bars := regimeBars(prices)
	a := NewRegimeAgent(regimeTestSource{"510300": bars, "513100": bars[:199]})
	a.Policy = RegimeAsset
	a.AsOf = bars[199].Date.Add(16 * time.Hour)
	top := []types.ScoredETF{{ETF: types.ETF{Code: "513100", Sector: "海外"}}, {ETF: types.ETF{Code: "518880", Sector: "贵金属"}}}
	market, risks := a.RunForCandidates(context.Background(), top)
	if market.Trend != "risk_off" {
		t.Fatalf("bad market %+v", market)
	}
	for code, r := range risks {
		if r.Trend != "unknown" || CapRecommendation("buy", r) != "avoid" || r.PositionCap != 0 {
			t.Errorf("%s bypassed missing/stale risk: %+v", code, r)
		}
	}
	a.DS = regimeTestSource{"510300": bars[:129]}
	market, _ = a.RunForCandidates(context.Background(), top)
	if market.Trend != "unknown" {
		t.Fatal("short history fabricated MA120")
	}
}

func TestSelectionPreservesRanksAndNeverPromotesHoldExemption(t *testing.T) {
	top := []types.ScoredETF{{ETF: types.ETF{Code: "A"}, Score: 90}, {ETF: types.ETF{Code: "B"}, Score: 80}, {ETF: types.ETF{Code: "held"}, Score: 70}}
	scr := &types.ScreenerResult{Top5: top, Best: top[0]}
	risks := map[string]*types.RegimeAnalysis{"A": {Trend: "risk_off"}, "B": {Trend: "bull", PositionCap: 1}, "held": {Trend: "bull", PositionCap: 1}}
	SelectRiskEligible(scr, risks, 2)
	if scr.Best.ETF.Code != "B" || scr.Top5[0].ETF.Code != "A" || scr.Top5[1].Score != 80 {
		t.Fatal("selection changed ranking")
	}
	risks["B"].Trend = "bear"
	scr.Best = top[0]
	SelectRiskEligible(scr, risks, 2)
	if scr.Best.ETF.Code != "A" {
		t.Fatal("promoted hold exemption")
	}
}

func TestAssetBypassIsWeakMarketOnlyAndLimited(t *testing.T) {
	up, down := make([]float64, 200), make([]float64, 200)
	for i := range up {
		up[i] = 100 + float64(i)*.1
		down[i] = 130 - float64(i)*.2
	}
	top := []types.ScoredETF{{ETF: types.ETF{Code: "513100", Sector: "海外"}}, {ETF: types.ETF{Code: "512800", Sector: "金融"}}}
	for _, weak := range []bool{false, true} {
		benchmark := regimeBars(up)
		if weak {
			benchmark = regimeBars(down)
		}
		a := NewRegimeAgent(regimeTestSource{"510300": benchmark, "513100": regimeBars(up)})
		a.Policy = RegimeAsset
		a.AsOf = benchmark[199].Date.Add(16 * time.Hour)
		market, risks := a.RunForCandidates(context.Background(), top)
		if weak {
			if risks["513100"].PositionCap != .2 || risks["513100"].Benchmark != "513100" || CapRecommendation("buy", risks["513100"]) != "buy" {
				t.Fatal("weak market bypass was not limited to20%")
			}
			if CapRecommendation("buy", risks["512800"]) != "avoid" {
				t.Fatal("A股绕过沪深300")
			}
		} else {
			if risks["513100"] != market || risks["512800"] != market {
				t.Fatal("healthy market did not preserve legacy behavior")
			}
		}
	}
	if NewRegimeAgent(nil).Policy != RegimeDefensive {
		t.Fatal("only the validated defensive candidate should default on")
	}
}

func TestFinalAndPreOpenUseEachCandidatesRisk(t *testing.T) {
	st := decisionTestState("bull")
	st.CandidateRegimes = map[string]*types.RegimeAnalysis{"513100": st.Regime, "512800": {Trend: "risk_off", PositionCap: 0}}
	dec := &types.FinalDecision{TargetETF: st.Screener.Best}
	RuleBasedDecision(dec, st)
	if dec.PositionCap != 1 {
		t.Fatal("main position cap missing")
	}
	for _, p := range dec.Picks {
		if p.ETFCode == "512800" && (p.Recommendation != "avoid" || p.PositionCap != 0) {
			t.Fatal("backup bypassed risk")
		}
	}
	st.Final = &types.FinalDecision{Recommendation: "buy"}
	out := &types.PreOpenAnalysis{Snapshots: []types.PreOpenSnapshot{{ETFCode: "513100", Verdict: "enter", AdjEntry: 2}, {ETFCode: "512800", Verdict: "enter", AdjEntry: 1}}}
	applyPreOpenDecisionLimit(out, st)
	if out.Snapshots[0].AdjEntry != 2 || out.Snapshots[1].AdjEntry != 0 || out.Snapshots[1].Verdict != "abandon" {
		t.Fatal("preopen candidate gate mismatch")
	}
	if CapRecommendation("buy", RegimeForCode(st, "missing")) != "avoid" {
		t.Fatal("missing candidate bypassed risk")
	}
}

func TestDefensiveGoldAndBondStillRequireOwnBullTrend(t *testing.T) {
	up, down, flat := make([]float64, 200), make([]float64, 200), make([]float64, 200)
	for i := range up {
		up[i] = 100 + float64(i)*.1
		down[i] = 130 - float64(i)*.2
		flat[i] = 100
	}
	top := []types.ScoredETF{{ETF: types.ETF{Code: "518880", Sector: "贵金属"}}, {ETF: types.ETF{Code: "511090", Sector: "债券"}}, {ETF: types.ETF{Code: "513100", Sector: "海外"}}}
	for _, goldUp := range []bool{false, true} {
		gold := regimeBars(flat)
		if goldUp {
			gold = regimeBars(up)
		}
		a := NewRegimeAgent(regimeTestSource{"510300": regimeBars(down), "518880": gold, "511090": regimeBars(up), "513100": regimeBars(up)})
		a.Policy = RegimeDefensive
		a.AsOf = gold[199].Date.Add(16 * time.Hour)
		_, risks := a.RunForCandidates(context.Background(), top)
		if (CapRecommendation("buy", risks["518880"]) == "buy") != goldUp {
			t.Fatal("gold bypass did not require own bull trend")
		}
		if risks["511090"].PositionCap != .2 || CapRecommendation("buy", risks["513100"]) != "buy" || risks["513100"].PositionCap != 1 {
			t.Fatal("defensive policy misclassified equity or bond")
		}
	}
}

func TestHS300ExemptionIsLimitedToSelectedCodesAndWeakMarkets(t *testing.T) {
	exempt := []string{"513520", "513100", "513400", "159529", "513030", "159329", "161226", "501018", "159985"}
	var top []types.ScoredETF
	for _, code := range exempt {
		top = append(top, types.ScoredETF{ETF: types.ETF{Code: code}})
	}
	others := []types.ETF{
		{Code: "513130", Sector: "港股"}, {Code: "513120", Sector: "港股"}, {Code: "513090", Sector: "港股"},
		{Code: "515220", Sector: "能源"}, {Code: "159865", Sector: "农产品"}, {Code: "510300", Sector: "宽基"},
		{Code: "999999", Sector: "海外"}, {Code: "159941", Sector: "海外"},
	}
	for _, e := range others {
		top = append(top, types.ScoredETF{ETF: e})
	}
	for _, tc := range []struct {
		trend string
		cap   float64
	}{
		{"bear", .4}, {"risk_off", 0}, {"bull", 1}, {"neutral_up", 1}, {"neutral", 1}, {"unknown", 0},
	} {
		a := NewRegimeAgent(nil)
		m := types.RegimeAnalysis{Benchmark: "510300", Policy: a.Policy, Trend: tc.trend, BaseTrend: tc.trend, Score: 27, PositionCap: tc.cap}
		before := m
		risks := a.CandidateRisks(context.Background(), &m, top)
		if m != before {
			t.Fatalf("豁免改写了共享大盘状态 %+v", m)
		}
		for _, code := range exempt {
			r := risks[code]
			if tc.trend == "bear" || tc.trend == "risk_off" {
				if r.Trend != TrendHS300Exempt || r.Score != m.Score || r.BaseTrend != m.Trend || r.PositionCap != 1 || CapRecommendation("buy", r) != "buy" {
					t.Errorf("%s %s 的权限或评分错误 %+v", code, m.Trend, r)
				}
			} else if r != &m {
				t.Errorf("%s 不应在 %s 修改风控 %+v", code, m.Trend, r)
			}
		}
		for _, e := range others {
			if risks[e.Code] != &m {
				t.Errorf("%s 意外获得豁免 %+v", e.Code, risks[e.Code])
			}
		}
		a.Policy = RegimeLegacy
		if r := a.CandidateRisks(context.Background(), &m, top)["513030"]; r != &m {
			t.Fatalf("legacy 应保留全资产沪深300限制 %+v", r)
		}
	}
}

func TestSectorMomentumGateAndRanking(t *testing.T) {
	up, down := make([]float64, 200), make([]float64, 200)
	for i := range up {
		up[i] = 100 + float64(i)
		down[i] = 300 - float64(i)
	}
	bars := regimeBars(up)
	candidate := types.ScoredETF{ETF: types.ETF{Code: "512690", Sector: "消费", History: bars}, Action: string(ActionBuy),
		Indicators: map[string]float64{"MA20": 280, "MA60": 250}}
	broad := candidate
	broad.ETF.Code, broad.ETF.Sector = "588080", "宽基"
	late := candidate
	late.ETF.Code = "515170"
	top := []types.ScoredETF{broad, candidate, broad, broad, broad, late}
	for _, tc := range []struct {
		prices        []float64
		weak, missing bool
	}{{up, false, false}, {down, true, false}, {nil, false, true}} {
		a := NewRegimeAgent(regimeTestSource{"510300": regimeBars(tc.prices)})
		a.Policy, a.AsOf = RegimeSector, bars[199].Date.Add(16*time.Hour)
		market, risk := a.RunForCandidates(context.Background(), top)
		if !tc.weak {
			if risk["512690"] != market || (tc.missing && CapRecommendation("buy", market) != "avoid") {
				t.Fatalf("unexpected market bypass: %+v", risk["512690"])
			}
			continue
		}
		r := risk["512690"]
		if market.Trend != "risk_off" || r.Trend != RegimeSector || r.Score != market.Score || r.PositionCap != .2 || CapRecommendation("strong_buy", r) != "buy" {
			t.Fatalf("invalid sector budget %+v", r)
		}
		if risk["588080"] != market || risk["515170"] != market {
			t.Fatal("broad ETF or appended holding bypassed risk")
		}
		scr := &types.ScreenerResult{Top5: top, Best: broad}
		SelectRiskEligible(scr, risk, 5)
		if scr.Best.ETF.Code != candidate.ETF.Code || scr.Top5[0].ETF.Code != broad.ETF.Code {
			t.Fatal("wrong target or reordered momentum rank")
		}
		if IsDomesticSector(types.ETF{Code: "159985", Sector: "农产品"}) {
			t.Fatal("commodity treated as equity")
		}
	}
}

func TestSectorMomentumUsesAlignedPreviewAndRequiresConfirmation(t *testing.T) {
	prices := make([]float64, 61)
	for i := range prices {
		prices[i] = 100 + float64(i)
	}
	bars := regimeBars(prices)
	bars[60].IsPartial = true
	market := &types.RegimeAnalysis{Trend: "risk_off", Benchmark: "510300", AsOfDate: bars[59].Date.Format("2006-01-02"), Policy: RegimeSector}
	e := types.ScoredETF{ETF: types.ETF{Code: "512690", Sector: "消费", History: bars}, Action: "buy", Indicators: map[string]float64{"MA20": 150, "MA60": 140}}
	if sectorMomentumRisk(e, market, bars[60].Date).Trend != RegimeSector {
		t.Fatal("aligned preview rejected")
	}
	if sectorMomentumRisk(e, market, bars[59].Date).Trend != "unknown" {
		t.Fatal("future preview accepted")
	}
	e.Action = "hold_only"
	if sectorMomentumRisk(e, market, bars[60].Date).Trend != "risk_off" {
		t.Fatal("fading momentum qualified")
	}
	e.Action, e.Indicators["MA60"] = "buy", 155
	if sectorMomentumRisk(e, market, bars[60].Date).Trend != "risk_off" {
		t.Fatal("weak medium trend qualified")
	}
	market.AsOfDate = bars[58].Date.Format("2006-01-02")
	if sectorMomentumRisk(e, market, bars[60].Date).Trend != "unknown" {
		t.Fatal("stale history accepted")
	}
}

func TestLimitedDecisionDoesNotAuthorizeAddingToEveryHolding(t *testing.T) {
	st := decisionTestState("risk_off")
	st.Screener.Best = st.Screener.Top5[1]
	r := *st.Regime
	r.Trend, r.PositionCap = RegimeSector, .2
	st.CandidateRegimes = map[string]*types.RegimeAnalysis{"513100": st.Regime, "512800": &r}
	st.Regime = &r
	dec := &types.FinalDecision{}
	RuleBasedDecision(dec, st)
	if dec.Recommendation != "buy" || dec.PositionCap != .2 || dec.TargetETF.ETF.Code != "512800" {
		t.Fatalf("wrong decision: %+v", dec)
	}
	for _, p := range dec.Picks {
		if p.ETFCode == "513100" && (p.Recommendation != "avoid" || p.PositionCap != 0) {
			t.Fatalf("blocked alternative %+v", p)
		}
	}
	st.Screener.Top5[0].Action = "strong_buy"
	advice := BuildHoldAdvice("513100", st.Screener.Top5, dec)
	if advice.BestCode != "512800" || !strings.Contains(advice.Suggestion, "自身风控") {
		t.Fatal(advice)
	}
}
