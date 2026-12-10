package backtest

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/multi-agents-etf-trade-strategy/types"
)

func TestNewEngineUsesExecutableBacktestDefaults(t *testing.T) {
	eng := NewEngine(nil)
	if !eng.EntryNextOpen {
		t.Fatal("EntryNextOpen must default to true to avoid same-close lookahead")
	}
	if eng.MinHistoryBars != 60 {
		t.Fatalf("MinHistoryBars=%d, want 60", eng.MinHistoryBars)
	}
}

type replaySource map[string][]types.KLine

func (s replaySource) ListAllETFs() ([]types.ETF, error) { return nil, nil }
func (s replaySource) GetKLine(code string, days int) ([]types.KLine, error) {
	return s.GetKLineAsOf(code, days, time.Time{})
}
func (s replaySource) GetKLineAsOf(code string, days int, at time.Time) ([]types.KLine, error) {
	var out []types.KLine
	for _, k := range s[code] {
		if at.IsZero() || k.Date.Format("2006-01-02") <= at.Format("2006-01-02") {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no history")
	}
	if len(out) > days {
		out = out[len(out)-days:]
	}
	return out, nil
}

func replayBars(opens, closes []float64) []types.KLine {
	start, _ := time.Parse("2006-01-02", "2025-01-06")
	out := make([]types.KLine, len(closes))
	for i, c := range closes {
		out[i] = types.KLine{Date: start.AddDate(0, 0, i), Open: opens[i], Close: c}
	}
	return out
}

func TestRegimeReplayEntryAndRiskExitBothUseNextOpen(t *testing.T) {
	bars := replayBars([]float64{100, 110, 70}, []float64{100, 90, 80})
	e := NewEngine(replaySource{"A": bars})
	e.CostPerSide = 0
	seen := 0
	r, err := e.replayRegimeSignals(context.Background(), bars, func(d time.Time, held string, cap float64) (regimeReplayTarget, error) {
		seen++
		if seen == 1 {
			return regimeReplayTarget{code: "A", cap: 1, signalDate: d}, nil
		}
		return regimeReplayTarget{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Trades) != 1 || r.Trades[0].EntryPrice != 110 || r.Trades[0].ExitPrice != 70 {
		t.Fatalf("not T+1: %+v", r.Trades)
	}
	if math.Abs(r.FinalEquity-70.0/110) > 1e-10 || math.Abs(r.EquityCurve[1].Equity-90.0/110) > 1e-10 {
		t.Fatal("NAV must mark to market, including overnight exit gap")
	}
	if r.Trades[0].AsOf != bars[0].Date || r.Trades[0].EntryDate != bars[1].Date || r.Trades[0].ExitDate != bars[2].Date {
		t.Fatal("signal/execution chronology wrong")
	}
}

func TestRegimeReplayCapChangeOnlyTradesDeltaAndCostsActualNotional(t *testing.T) {
	bars := replayBars([]float64{100, 100, 100, 100}, []float64{100, 100, 100, 100})
	e := NewEngine(replaySource{"A": bars})
	e.CostPerSide = .01
	i := 0
	r, err := e.replayRegimeSignals(context.Background(), bars, func(d time.Time, held string, cap float64) (regimeReplayTarget, error) {
		i++
		cap = .2
		if i > 1 {
			cap = .4
		}
		return regimeReplayTarget{code: "A", cap: cap, signalDate: d}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Entries != 2 || r.Orders != 3 {
		t.Fatalf("same cap caused churn or full rebuy: entries=%d orders=%d", r.Entries, r.Orders)
	}
	q1 := .2 / (100 * (1 + .2*.01))
	nav1 := 1 - q1*100*.01
	q2 := .4 * (nav1 + .01*q1*100) / (100 * (1 + .4*.01))
	want := 1 - q2*100*.02
	if math.Abs(r.FinalEquity-want) > 1e-10 {
		t.Fatalf("cash/fee accounting got %.12f want %.12f", r.FinalEquity, want)
	}
	// 全程risk_off目标为空，应没有成交、费用和价格风险。
	z, err := e.replayRegimeSignals(context.Background(), bars, func(time.Time, string, float64) (regimeReplayTarget, error) { return regimeReplayTarget{}, nil })
	if err != nil || z.Orders != 0 || z.FinalEquity != 1 || z.CashDays != 4 {
		t.Fatalf("risk-off entered: %+v %v", z, err)
	}
}

func TestRegimeReplayMissingQuoteDoesNotInventFill(t *testing.T) {
	bars := replayBars([]float64{100, 100, 50, 70}, []float64{100, 100, 50, 70})
	data := []types.KLine{bars[0], bars[1], bars[3]}
	e := NewEngine(replaySource{"A": data})
	e.CostPerSide = 0
	i := 0
	r, err := e.replayRegimeSignals(context.Background(), bars, func(d time.Time, held string, cap float64) (regimeReplayTarget, error) {
		i++
		if i == 1 {
			return regimeReplayTarget{code: "A", cap: 1, signalDate: d}, nil
		}
		return regimeReplayTarget{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Trades) != 1 || r.Trades[0].ExitDate != bars[3].Date || r.Trades[0].ExitPrice != 70 {
		t.Fatalf("invented suspension fill %+v", r.Trades)
	}
	if r.DelayedExecutionDays != 1 || r.StaleMarkDays != 1 || r.EquityCurve[2].Equity != 1 || math.Abs(r.FinalEquity-.7) > 1e-10 {
		t.Fatalf("missing quote accounting %+v", r)
	}
}

func TestRegimeReplayPriceChangesDoNotRebalanceSameCap(t *testing.T) {
	bars := replayBars([]float64{100, 100, 110, 120}, []float64{100, 110, 120, 130})
	e := NewEngine(replaySource{"A": bars})
	e.CostPerSide = 0
	r, err := e.replayRegimeSignals(context.Background(), bars, func(d time.Time, held string, cap float64) (regimeReplayTarget, error) {
		return regimeReplayTarget{code: "A", cap: .2, signalDate: d}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Entries != 1 || r.Orders != 2 || math.Abs(r.FinalEquity-1.06) > 1e-10 {
		t.Fatalf("unnecessary rebalance: %+v", r)
	}
}
