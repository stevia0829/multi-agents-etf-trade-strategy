package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/multi-agents-etf-trade-strategy/agent"
)

const DefaultPoolFile = "config/etf_pool.json"

// ETFPool 由本地回测导出，人工选择后随 Git 发布。排名相同时保持文件顺序。
type ETFPool struct {
	Group string             `json:"group"`
	AsOf  string             `json:"as_of,omitempty"`
	ETFs  agent.RotationPool `json:"etfs"`
}

var fundCode = regexp.MustCompile(`^[0-9]{6}$`)

func (p ETFPool) Validate() error {
	if strings.TrimSpace(p.Group) == "" || strings.ContainsAny(p.Group, "\r\n") || len(p.ETFs) == 0 {
		return fmt.Errorf("候选池必须指定组名和非空名单")
	}
	if p.AsOf != "" {
		if _, err := time.Parse(time.DateOnly, p.AsOf); err != nil {
			return fmt.Errorf("候选池数据日期无效 %q", p.AsOf)
		}
	}
	seen := make(map[string]bool, len(p.ETFs))
	for i, f := range p.ETFs {
		if !fundCode.MatchString(f.Code) || strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Sector) == "" ||
			strings.TrimSpace(f.Sector) != f.Sector || strings.ContainsAny(f.Name+f.Sector, "\r\n") {
			return fmt.Errorf("候选池第 %d 项代码、名称或板块无效", i+1)
		}
		if seen[f.Code] {
			return fmt.Errorf("候选池代码重复 %s", f.Code)
		}
		seen[f.Code] = true
	}
	return nil
}

// ID 标记有序名单，便于对照本地与服务器实际使用的版本。
func (p ETFPool) ID() string {
	data, _ := json.Marshal(p.ETFs)
	id := sha256.Sum256(data)
	return fmt.Sprintf("%x", id[:6])
}

func (p ETFPool) Label() string {
	s := fmt.Sprintf("%s 组 · %d 只 · %s", p.Group, len(p.ETFs), p.ID())
	if p.AsOf != "" {
		s += " · 数据截至 " + p.AsOf
	}
	return s
}

func LoadETFPool(path string) (ETFPool, error) {
	var p ETFPool
	data, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return ETFPool{}, fmt.Errorf("%s 解码失败：%w", path, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return ETFPool{}, fmt.Errorf("%s 存在多余内容", path)
	}
	if err := p.Validate(); err != nil {
		return ETFPool{}, fmt.Errorf("%s：%w", path, err)
	}
	return p, nil
}

// Save 先在同一目录完整落盘，校验或写入失败时原文件保持不变。
func (p ETFPool) Save(path string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".etf-pool-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err = f.Chmod(0644); err == nil {
		err = enc.Encode(p)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
