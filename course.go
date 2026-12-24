package main

import (
	"fmt"
	"strings"
	"time"
)

// 从第一次到现在的经过（A21d）。只看最近几句时，每次修补单看都合理，看不出一直在原地打转。
// 中途复查原来只拿到最近几句话，绝大多数都放行。
// 卡点的证据多半早就在记录里，要把经过从头连起来读才看得出。
// 所以由程序从原生记录列出每一轮：用户说了什么、动手几次、谁交回过、停下时说了什么。不判断，只列。
type course struct{ rows []courseRow }

type courseRow struct {
	line       int
	at         time.Time
	said, last string
	acts       int
	back       []int // 子代理交回的行
}

const (
	courseHead = 5  // 最初几轮：要求多半在这里说清。自定
	courseTail = 45 // 自定
	courseSaid = 160
	courseLast = 260
)

func (c *course) open(line int, stamp, said string) {
	at, _ := time.Parse(time.RFC3339, stamp)
	c.rows = append(c.rows, courseRow{line: line, at: at, said: said})
}

// 没有新输入、自己一直做的，每 reflectEvery 另起一行，否则几个小时的打转只剩最后一句。
func (c *course) row(line int, stamp string) *courseRow {
	at, _ := time.Parse(time.RFC3339, stamp)
	if n := len(c.rows); n == 0 || !at.IsZero() && at.Sub(c.rows[n-1].at) >= reflectEvery {
		c.rows = append(c.rows, courseRow{line: line, at: at})
	}
	return &c.rows[len(c.rows)-1]
}

// 最近一次输入以后动过手，或已经连着做了 reflectEvery。只问一句、查一下的轮不先派复查让用户等。
// 查资料的命令认不全，会算成动手，所以他刚开口 quickMax 以内先不派；计时照旧，过了再派。
func (c *course) working() bool {
	if len(c.rows) == 0 {
		return false
	}
	r := c.rows[len(c.rows)-1]
	return r.said == "" || r.acts > 0 && now().Sub(r.at) >= quickMax
}

func (c *course) text() string {
	if len(c.rows) == 0 {
		return ""
	}
	one := func(s string, n int) string { return cut(strings.Join(strings.Fields(s), " "), n) }
	var b strings.Builder
	b.WriteString("\n\n## 从第一次到现在的经过\n\n程序按原生记录列的，一轮一行。没写输入的是没有新话时接着做的。\n")
	for i, r := range c.rows {
		if skip := len(c.rows) - courseHead - courseTail; skip > 0 && i >= courseHead && i < courseHead+skip {
			if i == courseHead {
				fmt.Fprintf(&b, "- 中间 %d 轮没列，按行号回查\n", skip)
			}
			continue
		}
		fmt.Fprintf(&b, "- 第 %d 行 %s", r.line, r.at.Format("01-02 15:04"))
		if r.said != "" {
			b.WriteString(" " + one(r.said, courseSaid))
		}
		fmt.Fprintf(&b, "｜动手 %d 次", r.acts)
		if len(r.back) > 0 {
			b.WriteString("｜子代理交回：第 " + lineList(r.back) + " 行")
		}
		if r.last != "" {
			b.WriteString("｜停下时说：" + one(r.last, courseLast))
		}
		b.WriteString("\n")
	}
	return b.String()
}
