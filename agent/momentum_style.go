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

func (pool RotationPool) rankStyle(ctx context.Context, ds datasource.ETFDataSource, asOf time.Time, style string) (*types.ScreenerResult, error) {
	s := NewScreenerAgent(ds)
	s.AsOf = asOf
	s.Rotation.Pool = pool
	s.Rotation.Params.MinHistoryBars = 60
	s.Rotation.Params.setMomentumStyle(style)
	return s.Run(ctx)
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
	today, err := pool.rankStyle(ctx, ds, asOf, style)
	if err != nil {
		return result, err
	}
	if err := priorPool.confirmStyle(ctx, ds, today, &result, previousClose); err != nil {
		return result, err
	}
	risks := r.CandidateRisks(ctx, market, today.Top5)
	applyStyleRisk(&result, styleRanking{today, risks}, held)
	return result, nil
}

// confirmStyle 比较同一动量方案的原始第一名。昨日交易权限不影响今日确认，
// 今日的权限在确认结束后判断，不能把排名靠后的可买标的递补到第一名。
func (pool RotationPool) confirmStyle(ctx context.Context, ds datasource.ETFDataSource, today *types.ScreenerResult, result *StyleSignal, previousClose time.Time) error {
	if len(today.Top5) == 0 {
		result.Reason = "无合格候选"
		return nil
	}
	priorDate := ""
	if !previousClose.IsZero() {
		priorDate = previousClose.Format(time.DateOnly)
		if priorDate >= result.SignalDate {
			return fmt.Errorf("两日确认需要前一交易日")
		}
		prior, err := pool.rankStyle(ctx, ds, previousClose, result.Style)
		if err != nil {
			return err
		}
		if len(prior.Top5) > 0 {
			e := prior.Top5[0].ETF
			if h := e.History; len(h) > 0 && !h[len(h)-1].IsPartial && h[len(h)-1].Date.Format(time.DateOnly) == priorDate {
				result.PreviousLeader = e.Code
			}
		}
	}
	confirmEntry(result, today.Top5[0].ETF, priorDate)
	return nil
}

func confirmEntry(s *StyleSignal, e types.ETF, priorDate string) {
	s.Leader = e.Code
	h := e.History
	switch {
	case s.PreviousLeader == "":
		s.Reason = "连续两日确认未满足，前一交易日无有效首选"
	case s.PreviousLeader != s.Leader:
		s.Reason = fmt.Sprintf("连续两日确认未满足，首选从 %s 变为 %s", s.PreviousLeader, s.Leader)
	case len(h) < 2 || h[len(h)-1].Date.Format(time.DateOnly) != s.SignalDate ||
		h[len(h)-2].Date.Format(time.DateOnly) != priorDate || h[len(h)-2].IsPartial:
		s.Reason = "连续两日首选相同，缺少相邻交易日的有效价格"
	case !(h[len(h)-1].Close > h[len(h)-2].Close && h[len(h)-2].Close > 0):
		s.Reason = "连续两日首选相同，信号价未高于昨收"
	default:
		s.EntryConfirmed = true
		s.Reason = "连续两日确认通过，信号价高于昨收"
	}
}

// applyStyleRisk 只限制最终目标。等待确认期间，主排名内仍符合条件的旧仓
// 按自身风控续持。风控可以否决已确认的交易，但不回写动量首选或确认结果。
func applyStyleRisk(s *StyleSignal, today styleRanking, held string) {
	if len(today.screen.Top5) == 0 {
		return
	}
	best := today.screen.Top5[0]
	risk := today.risks[s.Leader]
	if risk == nil || risk.Trend == "unknown" {
		s.Target = held
		s.KeepAllocation = true
		s.Reason += "。标的风控缺失，维持原仓位"
		return
	}
	if risk.Trend == TrendHS300Exempt {
		s.Reason += "。" + s.Leader + " 豁免沪深300交易限制"
	}
	if held != s.Leader && !s.EntryConfirmed {
		for _, c := range today.screen.Top5 {
			if c.ETF.Code == held && today.eligible(c) && c.Action != string(ActionAvoid) {
				best, risk = c, today.risks[held]
				break
			}
		}
		if best.ETF.Code != held {
			s.Reason += "。目标为空仓"
			return
		}
	}
	if !today.eligible(best) && !(held == best.ETF.Code && risk.Trend == "bear" && risk.PositionCap > 0) {
		gate := "标的风控"
		if risk.Benchmark == "510300" {
			gate = "沪深300风控"
		}
		s.Reason += "。" + gate + "限制，目标为空仓"
		return
	}
	if best.ETF.Code == held {
		s.Reason += "。按风控上限续持 " + held
	}
	s.Target, s.Name, s.Sector = best.ETF.Code, best.ETF.Name, best.ETF.Sector
	s.Cap, s.Score, s.AssetTrend = risk.PositionCap, best.Score, risk.Trend
}

// ConfirmDailyRanking 将同一套纯量化入场与续持规则作用于日报已完成的排名。
// 使用基准的相邻交易日，覆盖周末、休市及盘前读取上一交易日收盘的情况。
func ConfirmDailyRanking(ctx context.Context, s *ScreenerAgent, r *RegimeAgent, rule string, st *types.AgentState) (*StyleSignal, error) {
	result, err := confirmDailyLeaders(ctx, s, r, rule, st)
	if err != nil {
		return nil, err
	}
	// 报告保留全部候选的逐只风控，追加的持仓观察位不参与续持决策。
	st.CandidateRegimes = r.CandidateRisks(ctx, st.MarketRegime, st.Screener.Top5)
	if result.KeepAllocation || len(st.Screener.Top5) == 0 {
		return result, nil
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
		if c.ETF.Code == result.Leader {
			held = c.ETF.Code
			break
		}
		if held == "" && ranking.eligible(c) && c.Action != string(ActionAvoid) {
			held = c.ETF.Code
		}
	}
	applyStyleRisk(result, ranking, held)
	return result, nil
}

func confirmDailyLeaders(ctx context.Context, s *ScreenerAgent, r *RegimeAgent, rule string, st *types.AgentState) (*StyleSignal, error) {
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
	err = priorPool.confirmStyle(ctx, s.DS, st.Screener, &result, prior)
	return &result, err
}
