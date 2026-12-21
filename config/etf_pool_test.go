package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/multi-agents-etf-trade-strategy/agent"
)

func TestPoolFileValidatesBeforeReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "etf_pool.json")
	original := ETFPool{Group: "A", ETFs: agent.Strategy3Pool}
	if err := original.Save(path); err != nil {
		t.Fatal(err)
	}
	for _, entries := range []agent.RotationPool{
		{}, {agent.Strategy3Pool[0], agent.Strategy3Pool[0]},
		{{Code: "15985", Name: "测试", Sector: "宽基"}},
		{{Code: "159851", Name: "测试", Sector: " "}},
	} {
		if err := (ETFPool{Group: "试验", ETFs: entries}).Save(path); err == nil {
			t.Fatalf("接受了无效名单 %v", entries)
		}
	}
	loaded, err := LoadETFPool(path)
	if err != nil || !slices.Equal(loaded.ETFs, original.ETFs) || loaded.ID() != original.ID() {
		t.Fatalf("无效输入破坏原名单 %v", err)
	}
	loaded.ETFs[0], loaded.ETFs[1] = loaded.ETFs[1], loaded.ETFs[0]
	if original.ID() == loaded.ID() {
		t.Fatal("变更顺序应生成不同的版本号")
	}
	for _, bad := range []string{
		`{"group":"A","etfs":[]}`,
		`{"group":"A","etfs":[{"code":"159851","name":"基金","sector":"金融","secor":"金融"}]}`,
		`{"group":"A","etfs":[{"code":"159851","name":"基金","sector":"金融"}]} {}`,
	} {
		if err := os.WriteFile(path, []byte(bad), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadETFPool(path); err == nil {
			t.Fatalf("错误接受了 %s", bad)
		}
	}
}
