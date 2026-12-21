package datasource

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDailyAmountsUsesReportedTurnoverOnly(t *testing.T) {
	ds := NewEastMoneyDataSource()
	ds.HTTPClient = &http.Client{Transport: indexTestTransport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("end") != "20261130" || !strings.Contains(q.Get("fields2"), "f57") {
			t.Fatalf("未按截止日请求实际成交额 %s", r.URL)
		}
		return indexResponse(200, `{"data":{"code":"159378","klines":[
			"2026-11-25,1,1,1,1,77,12345678.90",
			"2026-11-26,1,1,1,1,99",
			"2026-11-27,1,1,1,1,100,-",
			"2026-11-30,1,1,1,1,0,0",
			"2026-12-01,1,1,1,1,125,50000000"
		]}}`), nil
	})}
	date, _ := time.Parse(time.DateOnly, "2026-11-30")
	got := ds.DailyAmounts("159378", 60, date)
	if zero, ok := got["2026-11-30"]; len(got) != 2 || got["2026-11-25"] != 12345678.9 || !ok || zero != 0 {
		t.Fatalf("成交额、缺报或截止日处理错误 %v", got)
	}
	if len(ds.DailyAmounts("159890", 60, date)) != 0 {
		t.Fatal("返回代码错误时应拒绝成交额")
	}
}

func TestLOFHistoryUsesShenzhenInBothExistingSources(t *testing.T) {
	for _, code := range []string{"161226", "160211", "518880"} {
		prefix, secid := "sz", "0."
		if code == "518880" {
			prefix, secid = "sh", "1."
		}
		ds := NewEastMoneyDataSource()
		ds.HTTPClient = &http.Client{Transport: indexTestTransport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "web.ifzq.gtimg.cn":
				if !strings.HasPrefix(r.URL.Query().Get("param"), prefix+code+",day,") {
					t.Errorf("wrong Tencent market: %s", r.URL)
				}
				return indexResponse(200, fmt.Sprintf(`{"code":0,"data":{"%s%s":{"qfqday":[["2026-11-05","1","1.1","1.2","0.9","100"]]}}}`, prefix, code)), nil
			case "push2his.eastmoney.com":
				if r.URL.Query().Get("secid") != secid+code {
					t.Errorf("wrong EastMoney market: %s", r.URL)
				}
				return indexResponse(200, `{"data":{"klines":["2026-11-05,1,1.1,1.2,0.9,100"]}}`), nil
			default:
				return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
			}
		})}
		date, _ := time.Parse("2006-01-02", "2026-11-05")
		if got := ds.fetchTencentKLine(code, 1, date); len(got) != 1 || got[0].Close != 1.1 {
			t.Fatal("Tencent LOF history missing or invalid")
		}
		if got := ds.fetchEastMoneyKLine(code, 1, date); len(got) != 1 || got[0].Close != 1.1 {
			t.Fatal("EastMoney LOF history missing or invalid")
		}
		if etfSecid(code) != secid+code {
			t.Fatal("moneyflow market inconsistent")
		}
	}
}
