#!/bin/bash
# 从项目原有的腾讯报价更新正式名单中的基金名称，保留代码、顺序、板块和回测日期。
# 默认只查看差异。选定名单后可在本地显式传 --apply，服务器无需定时更新。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$SCRIPT_DIR/.."

python3 - "$@" <<'PYEOF'
import json, os, re, sys, tempfile
from pathlib import Path

if sys.argv[1:] not in ([], ['--apply']):
    sys.exit('usage: bash scripts/update_etf_names.sh [--apply]')
path = Path("config/etf_pool.json")
original = path.read_bytes()
plan = json.loads(original)
codes = [fund['code'] for fund in plan['etfs']]
if not codes or len(set(codes)) != len(codes) or not all(re.fullmatch(r'[0-9]{6}', c) for c in codes):
    sys.exit("Invalid ETF codes")

# 2) Batch fetch via Tencent qt.gtimg.cn
import urllib.request, time
new_names = {}
SZ_PREFIX = {"159", "16"}
BATCH = 50
for b in range(0, len(codes), BATCH):
    batch = codes[b:b+BATCH]
    symbols = [f"sz{c}" if c[:3] in SZ_PREFIX or c[:2] in SZ_PREFIX else f"sh{c}" for c in batch]
    url = "https://qt.gtimg.cn/q=" + ",".join(symbols)
    try:
        req = urllib.request.Request(url)
        req.add_header("User-Agent", "Mozilla/5.0")
        with urllib.request.urlopen(req, timeout=15) as resp:
            text = resp.read().decode("gbk", errors="ignore")
        for line in text.strip().split("\n"):
            m2 = re.search(r'v_s[hz](\d+)="\d+~([^~]+)', line)
            if m2:
                new_names[m2.group(1)] = m2.group(2)
    except Exception as e:
        print(f"[warn] batch query failed: {e}", file=sys.stderr)
    time.sleep(0.5)

print(f"Fetched {len(new_names)}/{len(codes)} ETF names")

changed = 0
for fund in plan["etfs"]:
    code = fund["code"]
    name = new_names.get(code)
    if name and name != fund["name"]:
        print(f"{code}  {fund['name']} -> {name}")
        fund["name"] = name
        changed += 1

if not new_names:
    sys.exit("No quotes received. File unchanged.")
if changed and sys.argv[1:] == ['--apply']:
    if path.read_bytes() != original:
        sys.exit("Pool changed during lookup. File unchanged.")
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False, encoding="utf-8") as f:
        json.dump(plan, f, indent=2, ensure_ascii=False)
        f.write(chr(10))
    os.chmod(f.name, 0o644)
    os.replace(f.name, path)
    print(f"Updated {changed} ETF names in {path}")
else:
    print(f"{changed} changes. File unchanged.")
PYEOF
