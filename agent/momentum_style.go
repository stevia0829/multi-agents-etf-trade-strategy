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

type StyleSignal = types.StyleSignal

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

func (pool RotationPool) rankStyle(ctx context.Context, ds datasource.ETFDataSource, asOf time.Time, style string, regime *RegimeAgent, market *types.RegimeAnalysis) (styleRanking, error) {
	s := NewScreenerAgent(ds)
	s.AsOf = asOf
	s.Rotation.Pool = pool
	s.Rotation.Params.MinHistoryBars = 60
	s.Rotation.Params.setMomentumStyle(style)
	scr, err := s.Run(ctx)
	if err != nil {
		return styleRanking{}, err
	}
	risks := regime.CandidateRisks(ctx, market, scr.Top5)
	SelectRiskEligible(scr, risks, s.TopN)
	return styleRanking{scr, risks}, nil
}

// EvaluateStyleSignal 使用所选方案在相邻两日的独立排名；切换日不会拼接两个方案的第一名。
// asOf 为零时使用实时尾盘数据源；previousClose 为前一交易日收盘后的历史锚点，零值表示无确认历史。
func EvaluateStyleSignal(ctx context.Context, ds datasource.ETFDataSource, rule string, day, asOf, previousClose time.Time, held string) (StyleSignal, error) {
	return Strategy3Pool.EvaluateStyleSignal(ctx, ds, rule, day, asOf, previousClose, held, Strategy3Pool)
}

// EvaluateStyleSignal 切换候选池时按前一日实际生效的名单回看，防止新入池标的提前一天获得确认。
func (pool RotationPool) EvaluateStyleSignal(ctx context.Context, ds datasource.ETFDataSource, rule string, day, asOf, previousClose time.Time, held string, priorPool RotationPool) (StyleSignal, error) {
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
	today, err := pool.rankStyle(ctx, ds, asOf, style, r, market)
	if err != nil {
		return result, err
	}
	return priorPool.confirmStyle(ctx, ds, r, today, result, previousClose, held)
}

func (pool RotationPool) confirmStyle(ctx context.Context, ds datasource.ETFDataSource, regime *RegimeAgent, today styleRanking, result StyleSignal, previousClose time.Time, held string) (StyleSignal, error) {
	if !previousClose.IsZero() {
		if previousClose.Format("2006-01-02") >= result.SignalDate {
			return result, fmt.Errorf("两日确认需要前一交易日")
		}
		priorRegime := *regime
		priorRegime.AsOf = previousClose
		prevMarket, err := priorRegime.Run(ctx)
		if err != nil {
			return result, err
		}
		if prevMarket.AsOfDate != previousClose.Format("2006-01-02") {
			return result, fmt.Errorf("前日沪深300行情缺失")
		}
		prior, err := pool.rankStyle(ctx, ds, previousClose, result.Style, &priorRegime, prevMarket)
		if err != nil {
			return result, err
		}
		result.PreviousLeader = prior.leader()
	}
	decideStyle(&result, today, held)
	return result, nil
}

func decideStyle(s *StyleSignal, today styleRanking, held string) {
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
	h := best.ETF.History
	up := len(h) >= 2 && h[len(h)-1].Date.Format("2006-01-02") == s.SignalDate && h[len(h)-1].Close > h[len(h)-2].Close
	s.EntryConfirmed = s.Leader != "" && s.Leader == s.PreviousLeader && up
	if held != best.ETF.Code {
		if s.EntryConfirmed {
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

// ConfirmDailyRanking 将同一套纯量化入场与续持规则作用于日报已完成的排名。
// 使用基准的相邻交易日，覆盖周末、休市及盘前读取上一交易日收盘的情况。
func ConfirmDailyRanking(ctx context.Context, s *ScreenerAgent, r *RegimeAgent, rule string, st *types.AgentState) (*StyleSignal, error) {
	market := st.MarketRegime
	result := StyleSignal{MarketDate: market.AsOfDate, MarketTrend: market.Trend, PriceVsMA20: market.PriceVsMA20}
	style, err := MomentumStyle(rule, market)
	if err != nil {
		result.KeepAllocation, result.Reason = true, "大盘风控缺失，维持原仓位"
		return &result, nil
	}
	result.Style = style
	bars, err := s.DS.GetKLineAsOf(r.Benchmark, 2, s.AsOf)
	if err != nil || len(bars) < 2 {
		return nil, fmt.Errorf("缺少沪深300相邻交易日行情，无法确认量化权限")
	}
	last, prev := bars[len(bars)-1], bars[len(bars)-2]
	result.SignalDate = last.Date.Format("2006-01-02")
	priorDate := prev.Date.Format("2006-01-02")
	if priorDate >= result.SignalDate || (market.AsOfDate != result.SignalDate && market.AsOfDate != priorDate) {
		return nil, fmt.Errorf("沪深300风控日期与排名日期未对齐")
	}
	for _, code := range st.CurrentHolds {
		h, err := s.DS.GetKLineAsOf(code, 60, s.AsOf)
		if err != nil || len(h) < 60 || h[len(h)-1].Close <= 0 || h[len(h)-1].Date.Format("2006-01-02") != result.SignalDate {
			result.KeepAllocation, result.Reason = true, "持仓 "+code+" 的行情缺失，维持原仓位"
			return &result, nil
		}
	}
	if len(st.Screener.Top5) == 0 {
		result.Reason = "无合格候选"
		return &result, nil
	}
	screen := *st.Screener
	if s.TopN > 0 && len(screen.Top5) > s.TopN {
		screen.Top5 = screen.Top5[:s.TopN]
	}
	ranking := styleRanking{&screen, st.CandidateRegimes}
	held := ""
	for _, c := range screen.Top5 {
		if !c.IsCurrentHold {
			continue
		}
		if c.ETF.Code == screen.Best.ETF.Code {
			held = c.ETF.Code
			break
		}
		if held == "" && ranking.eligible(c) && c.Action != string(ActionAvoid) {
			held = c.ETF.Code
		}
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	prior, err := time.ParseInLocation("2006-01-02 15:04", priorDate+" 15:10", zone)
	if err != nil {
		return nil, err
	}
	priorPool := s.PriorPool
	if priorPool == nil {
		priorPool = s.Rotation.Pool
	}
	confirmed, err := priorPool.confirmStyle(ctx, s.DS, r, ranking, result, prior, held)
	return &confirmed, err
}
