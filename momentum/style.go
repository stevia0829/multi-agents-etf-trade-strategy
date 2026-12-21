package momentum

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/config"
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
		if !at.IsZero() && s.ETFDataSource != nil {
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

type poolSignal struct {
	Pool   string
	Signal agent.StyleSignal
}

func outputStylePreview(dir, rule string, now time.Time, plans []config.ETFPool, signals []poolSignal, missing []string, trial, skip bool) error {
	if trial {
		fmt.Println("试验名单，两日均按同一份假设名单计算，不更新正式信号历史。")
		dir = filepath.Join(dir, "pool-tests")
	}
	for _, row := range signals {
		s := row.Signal
		fmt.Println("候选池", row.Pool)
		fmt.Printf("沪深300 %s，风控日 %s，距MA20 %+.2f%%，动量 %s。\n", s.MarketTrend, s.MarketDate, 100*s.PriceVsMA20, s.Style)
		fmt.Printf("前日可买首选 %s，当日可买首选 %s。%s。\n", s.PreviousLeader, s.Leader, s.Reason)
		switch {
		case s.KeepAllocation:
			fmt.Println("维持现有仓位。")
		case s.Target == "":
			fmt.Println("目标为空仓。")
		default:
			fmt.Printf("目标 %s %s，仓位上限 %.0f%%。\n", s.Target, s.Name, 100*s.Cap)
		}
	}
	if skip {
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// 保留单组输出的 Signal 字段，防止四组试验被误作正式单组信号。
	result := struct {
		Rule          string
		Trial         bool
		Pool          string             `json:",omitempty"`
		Signal        *agent.StyleSignal `json:",omitempty"`
		Comparison    []poolSignal       `json:",omitempty"`
		MissingQuotes []string
	}{Rule: rule, Trial: trial, MissingQuotes: missing}
	prefix := "momentum-style-"
	if len(signals) == 1 {
		result.Pool, result.Signal = signals[0].Pool, &signals[0].Signal
		if trial {
			prefix += plans[0].ID() + "-"
		}
	} else {
		prefix = "pool-comparison-"
		result.Comparison = signals
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, prefix+rule+"-"+now.Format("20060102-150405")+".json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		return err
	}
	fmt.Println("风格信号已保存", path)
	if !trial {
		return plans[0].Save(historyPath(dir, now.Format(time.DateOnly)))
	}
	return nil
}

func runStylePreview(ctx context.Context, rule, held string, now time.Time, plans []config.ETFPool, historyDir string) ([]poolSignal, []string, error) {
	base := datasource.NewEastMoneyDataSource()
	ds, err := datasource.NewClosePreviewDataSource(base)
	if err != nil {
		return nil, nil, err
	}
	snap, missing := loadStyleSnapshot(ctx, ds, agent.RegimeDefensive, plans, []string{held})
	if err := ctx.Err(); err != nil {
		return nil, missing, err
	}
	if len(plans) > 1 && len(missing) != 0 {
		return nil, missing, fmt.Errorf("同批报价不完整，取消本次多组对照")
	}
	signals, err := evaluatePlans(ctx, snap, rule, held, now, plans, historyDir)
	if err != nil {
		return nil, missing, err
	}
	return signals, missing, ds.ValidateSnapshot(time.Now())
}

func evaluatePlans(ctx context.Context, snap styleSnapshot, rule, held string, now time.Time, plans []config.ETFPool, historyDir string) ([]poolSignal, error) {
	index := snap.bars["510300"]
	if len(index) < 2 || !index[len(index)-1].IsPartial || index[len(index)-1].Date.Format("2006-01-02") != now.Format("2006-01-02") {
		return nil, fmt.Errorf("当天沪深300快照缺失")
	}
	if held != "" && len(snap.bars[held]) == 0 {
		return nil, fmt.Errorf("当前持仓 %s 缺少当日有效报价", held)
	}
	prior := index[len(index)-2].Date
	prevClose := time.Date(prior.Year(), prior.Month(), prior.Day(), 15, 10, 0, 0, now.Location())
	var out []poolSignal
	for _, plan := range plans {
		previous := plan.ETFs
		// 试验按同一份假设名单回看两日，正式信号按当时实际生效名单确认。
		if historyDir != "" {
			var err error
			previous, err = priorLivePool(historyDir, prior, plan.ETFs)
			if err != nil {
				return nil, err
			}
		}
		s, err := plan.ETFs.EvaluateStyleSignal(ctx, snap, rule, now, time.Time{}, prevClose, held, previous)
		if err != nil {
			return nil, err
		}
		out = append(out, poolSignal{plan.Label(), s})
	}
	return out, ctx.Err()
}

// 沪深300及池外持仓也要取价，但不额外加入排名。每个代码只取一次。
func snapshotCodes(plans []config.ETFPool, holds []string) []string {
	var codes []string
	seen := make(map[string]bool)
	add := func(code string) {
		if !seen[code] && code != "" {
			codes = append(codes, code)
			seen[code] = true
		}
	}
	for _, p := range plans {
		for _, item := range p.ETFs {
			add(item.Code)
		}
	}
	add("510300")
	for _, code := range holds {
		add(code)
	}
	return codes
}

func loadStyleSnapshot(ctx context.Context, ds *datasource.ClosePreviewDataSource, policy string, plans []config.ETFPool, holds []string) (styleSnapshot, []string) {
	snap := styleSnapshot{ETFDataSource: ds, bars: map[string][]types.KLine{}}
	var mu sync.Mutex
	var missing []string
	workers := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, code := range snapshotCodes(plans, holds) {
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
		}(code)
	}
	wg.Wait()
	sort.Strings(missing)
	return snap, missing
}

type dailyCloseSnapshot struct {
	styleSnapshot
	datasource.RealtimeQuoter
}
