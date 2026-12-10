package momentum

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/datasource"
	"github.com/multi-agents-etf-trade-strategy/types"
)

// 一轮计算固定每只基金的一份行情，两日排名共用，避免重复拉取时临时报价发生变化。
type styleSnapshot struct {
	datasource.ETFDataSource
	bars map[string][]types.KLine
}

func (s styleSnapshot) GetKLineAsOf(code string, n int, at time.Time) ([]types.KLine, error) {
	rows := s.bars[code]
	if len(rows) == 0 {
		if !at.IsZero() {
			return s.ETFDataSource.GetKLineAsOf(code, n, at)
		}
		return nil, fmt.Errorf("%s 无有效尾盘快照", code)
	}
	if !at.IsZero() {
		date := at.Format("2006-01-02")
		end := sort.Search(len(rows), func(i int) bool { return rows[i].Date.Format("2006-01-02") > date })
		rows = rows[:end]
	}
	if n > 0 && len(rows) > n {
		rows = rows[len(rows)-n:]
	}
	return rows, nil
}

func runStylePreview(ctx context.Context, rule, held string, now time.Time) (agent.StyleSignal, []string, error) {
	base := datasource.NewEastMoneyDataSource()
	ds, err := datasource.NewClosePreviewDataSource(base)
	if err != nil {
		return agent.StyleSignal{}, nil, err
	}
	snap, missing := loadStyleSnapshot(ctx, ds, agent.RegimeDefensive)
	if err := ctx.Err(); err != nil {
		return agent.StyleSignal{}, missing, err
	}
	index := snap.bars["510300"]
	if len(index) < 2 || !index[len(index)-1].IsPartial || index[len(index)-1].Date.Format("2006-01-02") != now.Format("2006-01-02") {
		return agent.StyleSignal{}, missing, fmt.Errorf("当天沪深300快照缺失")
	}
	if held != "" && len(snap.bars[held]) == 0 {
		return agent.StyleSignal{}, missing, fmt.Errorf("当前持仓 %s 缺少当日有效报价", held)
	}
	prior := index[len(index)-2].Date
	prevClose := time.Date(prior.Year(), prior.Month(), prior.Day(), 15, 10, 0, 0, now.Location())
	s, err := agent.EvaluateStyleSignal(ctx, snap, rule, now, time.Time{}, prevClose, held)
	if err != nil {
		return s, missing, err
	}
	if err := ctx.Err(); err != nil {
		return s, missing, err
	}
	return s, missing, ds.ValidateSnapshot(time.Now())
}

// 两个尾盘入口共用同一轮行情，今日和前一交易日的排名从同一份历史中截取。
func loadStyleSnapshot(ctx context.Context, ds *datasource.ClosePreviewDataSource, policy string) (styleSnapshot, []string) {
	snap := styleSnapshot{ETFDataSource: ds, bars: map[string][]types.KLine{}}
	var mu sync.Mutex
	var missing []string
	workers := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, item := range agent.Strategy3Pool {
		if ctx.Err() != nil {
			break
		}
		workers <- struct{}{}
		wg.Add(1)
		go func(code string) {
			defer wg.Done()
			defer func() { <-workers }()
			if ctx.Err() != nil {
				return
			}
			count := 61
			if policy == agent.RegimeAsset || policy == agent.RegimeRecovery || code == "510300" || code == "518880" || code == "518850" || code == "511090" {
				count = 201
			}
			bars, err := ds.GetKLine(code, count)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(bars) == 0 {
				missing = append(missing, code)
				return
			}
			snap.bars[code] = bars
		}(item.Code)
	}
	wg.Wait()
	sort.Strings(missing)
	return snap, missing
}

type dailyCloseSnapshot struct {
	styleSnapshot
	datasource.RealtimeQuoter
}
