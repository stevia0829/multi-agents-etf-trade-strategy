package datasource

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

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
