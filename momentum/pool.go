package momentum

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
	"github.com/multi-agents-etf-trade-strategy/config"
)

// 正式运行仅使用 Git 发布的文件。试验文件和月度报告不得自动接管正式名单。
func livePool(path, dir string, now time.Time) (config.ETFPool, string, error) {
	if path != "" {
		p, err := config.LoadETFPool(path)
		return p, path, err
	}
	p, err := config.LoadETFPool(config.DefaultPoolFile)
	if err == nil {
		return p, config.DefaultPoolFile, nil
	}
	// 正式文件损坏时，仅回退到这台机器已经成功运行过的名单。
	history := filepath.Join(dir, "pool-history")
	files, _ := os.ReadDir(history)
	for i := len(files) - 1; i >= 0; i-- {
		date, parseErr := time.Parse("2006-01-02.json", files[i].Name())
		if parseErr != nil || date.Format(time.DateOnly) > now.Format(time.DateOnly) {
			continue
		}
		backup := filepath.Join(history, files[i].Name())
		if cached, readErr := config.LoadETFPool(backup); readErr == nil {
			fmt.Fprintf(os.Stderr, "警告：%v，沿用已归档的正式候选池 %s\n", err, backup)
			return cached, backup, nil
		}
	}
	return config.ETFPool{}, "", fmt.Errorf("正式池不可用且没有有效的本机历史记录：%w", err)
}

func historyPath(dir, day string) string {
	return filepath.Join(dir, "pool-history", day+".json")
}

// 服务器拉取代码的日期可能晚于选池日。用服务器上个交易日实用名单确认，
// 不能用本地回测日期推测哪天切换。上线前的原始 62 只保留原确认行为。
func priorLivePool(dir string, prior time.Time, current agent.RotationPool) (agent.RotationPool, error) {
	last, err := config.LoadETFPool(historyPath(dir, prior.Format(time.DateOnly)))
	if err == nil {
		return last.ETFs, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if slices.EqualFunc(current, agent.Strategy3Pool, func(a, b agent.PoolEntry) bool {
		return a.Code == b.Code && a.Sector == b.Sector
	}) {
		return current, nil
	}
	fmt.Fprintln(os.Stderr, "缺少前一交易日的正式名单，本次仅记录首选，暂停新买和换入。")
	return agent.RotationPool{}, nil
}

func loadComparison(dir string) ([]config.ETFPool, error) {
	var plans []config.ETFPool
	for _, group := range []string{"A", "B", "C", "D"} {
		p, err := config.LoadETFPool(filepath.Join(dir, "pool-"+group+".json"))
		if err != nil {
			return nil, err
		}
		if p.Group != group || p.AsOf == "" || len(plans) > 0 && p.AsOf != plans[0].AsOf {
			return nil, fmt.Errorf("候选文件 %s 组名或数据日期不一致", group)
		}
		plans = append(plans, p)
	}
	return plans, nil
}
