package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/multi-agents-etf-trade-strategy/datasource"
	"github.com/multi-agents-etf-trade-strategy/types"
)

// MomentumStyle 在既有风控之外选择排名窗口。经验假设为弱市领涨延续性变差，
// 多周期与两日确认可减少追涨；急跌初期会滞后，震荡反弹中也可能错过机会。
func MomentumStyle(rule string, market *types.RegimeAnalysis) (string, error) {
	if market == nil || market.Trend == "" || market.Trend == "unknown" {
		return "", fmt.Errorf("沪深300状态未知，无法选择动量方案")
	}
	switch rule {
	case "single", "multi":
		return rule, nil
	case "weak", "weak-ma20":
		if market.Trend == "bear" || market.Trend == "risk_off" || (rule == "weak-ma20" && market.PriceVsMA20 < 0) {
			return "multi", nil
		}
		return "single", nil
	default:
		return "", fmt.Errorf("无效的风格规则 %q", rule)
	}
}

// StyleSignal 同时记录风格依据、两日可买首选与持仓决策。Cap 是目标仓位上限。
type StyleSignal struct {
	SignalDate     string
	MarketDate     string
	MarketTrend    string
	PriceVsMA20    float64
	Style          string
	PreviousLeader string
	Leader         string
	Target         string
	Name           string
	Sector         string
	AssetTrend     string
	Score          float64
	Cap            float64
	KeepAllocation bool
	Reason         string
}

type styleRanking struct {
	screen *types.ScreenerResult
	risks  map[string]*types.RegimeAnalysis
}

func (r styleRanking) eligible(c types.ScoredETF) bool {
	risk := r.risks[c.ETF.Code]
	return risk != nil && risk.PositionCap > 0 && CapRecommendation("buy", risk) == "buy"
}

func (r styleRanking) leader() string {
	if r.eligible(r.screen.Best) {
		return r.screen.Best.ETF.Code
	}
	return ""
}

func rankStyle(ctx context.Context, ds datasource.ETFDataSource, asOf time.Time, style string, regime *RegimeAgent, market *types.RegimeAnalysis) (styleRanking, error) {
	s := NewScreenerAgent(ds)
	s.AsOf = asOf
	s.Rotation.Params.MinHistoryBars = 60
	if style == "multi" {
		s.Rotation.Params.MultiWindowWindows = []int{10, 21, 40}
	}
	scr, err := s.Run(ctx)
	if err != nil {
		return styleRanking{}, err
	}
	risks := regime.candidateRisks(ctx, market, scr.Top5)
	SelectRiskEligible(scr, risks, s.TopN)
	return styleRanking{scr, risks}, nil
}

// EvaluateStyleSignal 使用所选方案在相邻两日的独立排名；切换日不会拼接两个方案的第一名。
// asOf 为零时使用实时尾盘数据源；previousClose 为前一交易日收盘后的历史锚点，零值表示无确认历史。
func EvaluateStyleSignal(ctx context.Context, ds datasource.ETFDataSource, rule string, day, asOf, previousClose time.Time, held string) (StyleSignal, error) {
	r := NewRegimeAgent(ds)
	r.Policy = RegimeDefensive
	r.AsOf = asOf
	market, err := r.Run(ctx)
	if err != nil {
		return StyleSignal{}, err
	}
	style, err := MomentumStyle(rule, market)
	if err != nil {
		return StyleSignal{}, err
	}
	result := StyleSignal{SignalDate: day.Format("2006-01-02"), MarketDate: market.AsOfDate, MarketTrend: market.Trend, PriceVsMA20: market.PriceVsMA20, Style: style}
	expectedMarketDate := result.SignalDate
	// 尾盘的沪深300风控只认已收盘的日线。日线对照可在同一天使用昨日风控和今日收盘排名。
	if asOf.IsZero() || asOf.Hour() < 15 {
		expectedMarketDate = previousClose.Format("2006-01-02")
		if previousClose.IsZero() && market.AsOfDate < result.SignalDate {
			expectedMarketDate = market.AsOfDate
		}
	}
	if market.AsOfDate != expectedMarketDate {
		return result, fmt.Errorf("沪深300风控日 %s 与预期 %s 不匹配", market.AsOfDate, expectedMarketDate)
	}
	today, err := rankStyle(ctx, ds, asOf, style, r, market)
	if err != nil {
		return result, err
	}
	if !previousClose.IsZero() {
		if previousClose.Format("2006-01-02") >= result.SignalDate {
			return result, fmt.Errorf("两日确认需要前一交易日")
		}
		r.AsOf = previousClose
		prevMarket, err := r.Run(ctx)
		if err != nil {
			return result, err
		}
		if prevMarket.AsOfDate != previousClose.Format("2006-01-02") {
			return result, fmt.Errorf("前日沪深300行情缺失")
		}
		prior, err := rankStyle(ctx, ds, previousClose, style, r, prevMarket)
		if err != nil {
			return result, err
		}
		result.PreviousLeader = prior.leader()
	}
	result.decide(today, held)
	return result, nil
}

func (s *StyleSignal) decide(today styleRanking, held string) {
	s.Leader = today.leader()
	best := today.screen.Best
	risk := today.risks[best.ETF.Code]
	if risk == nil || len(today.screen.Top5) == 0 {
		s.Reason = "无合格候选"
		return
	}
	if risk.Trend == "unknown" {
		s.Target = held
		s.KeepAllocation = true
		s.Reason = "标的风控缺失，维持原仓位"
		return
	}
	if s.Leader == "" && !(risk.Trend == "bear" && held == best.ETF.Code) {
		s.Reason = "风控限制，目标为空仓"
		return
	}
	s.Reason = "沿用当前标的及风控上限"
	if held != best.ETF.Code {
		h := best.ETF.History
		up := len(h) >= 2 && h[len(h)-1].Date.Format("2006-01-02") == s.SignalDate && h[len(h)-1].Close > h[len(h)-2].Close
		if s.Leader == s.PreviousLeader && s.Leader != "" && up {
			s.Reason = "同一方案连续两日获选，且信号价高于昨收"
		} else {
			s.Reason = "入场确认未满足，目标为空仓"
			found := false
			for _, c := range today.screen.Top5 {
				if c.ETF.Code == held && today.eligible(c) && c.Action != string(ActionAvoid) {
					best, risk, found = c, today.risks[held], true
					s.Reason = "新标的等待确认，原持仓仍合格"
					break
				}
			}
			if !found {
				return
			}
		}
	}
	s.Target, s.Name, s.Sector = best.ETF.Code, best.ETF.Name, best.ETF.Sector
	s.Cap, s.Score, s.AssetTrend = risk.PositionCap, best.Score, risk.Trend
}
