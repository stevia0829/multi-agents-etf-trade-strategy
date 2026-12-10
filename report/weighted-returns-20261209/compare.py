"""按近半年、近一年、2024 年以来的扣费净值比较策略。仅使用 Python 标准库。"""

import argparse
import bisect
import calendar
import csv
import math
from datetime import date
from pathlib import Path


def months_before(day, months):
    year, month = divmod(day.year * 12 + day.month - 1 - months, 12)
    month += 1
    return date(year, month, min(day.day, calendar.monthrange(year, month)[1]))


def ranking(path, weights):
    if any(w < 0 or not math.isfinite(w) for w in weights) or sum(weights) <= 0:
        raise ValueError("权重须为非负有限数，且至少一项大于零")
    with path.open(encoding="utf-8-sig", newline="") as source:
        reader = csv.DictReader(source)
        names = [c for c in reader.fieldnames or [] if c != "date"]
        rows = list(reader)
    days = [date.fromisoformat(row["date"]) for row in rows]
    if not names or not days or days != sorted(set(days)):
        raise ValueError("需提供日期唯一且递增的逐日净值及策略列")
    if days[0] > date(2024, 1, 2):
        raise ValueError("净值需覆盖 2024 年首个交易日")
    end = days[-1]
    since_2024 = max(0, bisect.bisect_left(days, date(2024, 1, 1)) - 1)
    bases = [bisect.bisect_right(days, months_before(end, m)) - 1 for m in (6, 12)]
    bases.append(since_2024)
    if min(bases) < 0 or max(bases) >= len(days) - 1 or end < date(2024, 1, 2):
        raise ValueError("样本未覆盖全部收益窗口")
    results = []
    for name in names:
        nav = [float(row[name]) for row in rows]
        if any(not math.isfinite(v) or v <= 0 for v in nav):
            raise ValueError(f"{name} 的净值缺失或无效")
        ratios = [nav[-1] / nav[i] for i in bases]
        daily_log = [math.log(r) / (len(nav) - 1 - i) for r, i in zip(ratios, bases)]
        average = sum(w * value for w, value in zip(weights, daily_log)) / sum(weights)
        score = 100 * math.expm1(126 * average)
        results.append((score, name, [r - 1 for r in ratios]))
    return sorted(results, key=lambda row: row[0], reverse=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--nav", type=Path, default=Path(__file__).with_name("nav.csv"))
    parser.add_argument("--weights", nargs=3, type=float, default=(50, 25, 25),
                        metavar=("半年", "一年", "长期"))
    args = parser.parse_args()
    print("评分\t近半年\t近一年\t2024年至今\t方案")
    for score, name, returns in ranking(args.nav, args.weights):
        print(f"{score:.2f}", *(f"{v:+.2%}" for v in returns), name, sep="\t")
