#!/bin/bash
# 把整套测试分成几份并行跑。用法：整套.sh [副本文件夹，默认这份仓库] [几份，默认 5]
# 几个副本同时跑会让带毫秒门槛的测试假红，所以排队：一次只跑一份。锁超过 5 分钟没更新当作死了。
export LC_ALL=C.UTF-8  # go 要在 PATH 里
W="${1:-$(cd "$(dirname "$0")/.." && pwd)}"; T="${TEMP:-${TMPDIR:-/tmp}}"; k=${2:-5}
S="$T/agent-hub-suite-$(basename "$W")"
L="$T/agent-hub-suite.lock"
mkdir -p "$S"
cd "$W" || exit 1
gofmt -l .; go vet . || exit 1
go test -c -o "$S/hub.test.exe" . || exit 1
until mkdir "$L" 2>/dev/null; do
  [ -n "$(find "$L" -maxdepth 0 -mmin +5 2>/dev/null)" ] && rmdir "$L" 2>/dev/null
  sleep 1
done
trap 'rmdir "$L" 2>/dev/null' EXIT
names=$("$S/hub.test.exe" -test.list '.*' | grep '^Test')
for i in $(seq 0 $((k-1))); do
  pick=$(echo "$names" | awk -v k=$k -v i=$i 'NR%k==i' | paste -sd'|')
  ( timeout 280 "$S/hub.test.exe" -test.run "^($pick)\$" -test.count=1 -test.v > "$S/all_$i.txt" 2>&1; echo "exit $?" >> "$S/all_$i.txt" ) &
done
wait
echo "测试 $(echo "$names" | wc -l) 条，绿 $(cat $S/all_[0-9].txt | grep -c '^--- PASS')，红 $(cat $S/all_[0-9].txt | grep -c '^--- FAIL')，跳过 $(cat $S/all_[0-9].txt | grep -c '^--- SKIP')；没跑完的份：$(grep -L '^exit 0' $S/all_[0-9].txt | wc -l)"
cat $S/all_[0-9].txt | grep -A12 '^--- FAIL' | cut -c1-500 | head -80
rm -f "$S/hub.test.exe"
