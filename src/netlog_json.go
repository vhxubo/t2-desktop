package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

/* ------------------------------------------------------------------
   响应体查看器：整段展示、搜索、点行复制该节点的 JSON
---------------------------------------------------------------- */

// 正文可能到几百 KB，直接塞进一个 Text 会拖垮排版（实测 1 MB 一帧 175 ms）。
// 这里把它切成「一行一个节点」的虚拟列表：只排版视口里的那几十行，几千行
// 也和十几行一样快；行本身可点，点哪行就复制哪颗子树的 JSON。
const (
	// netLogBodyRowChars 是单行显示的字符上限：再长的值切成几段排，点任一段
	// 复制的都是整个节点，不会被切段影响。
	netLogBodyRowChars = 360
	// netLogBodyPaneHeight 是查看器的高度（DIP）。
	netLogBodyPaneHeight = 360
	// netLogBodyIndent 是 JSON 缩进。
	netLogBodyIndent = "  "
)

// netLogBodyRow 是查看器里的一行：显示文本、节点路径、命中的小写文本，以及
// 点行时复制的逻辑行区间 From..To（含两端）。
type netLogBodyRow struct {
	Text  string
	Path  string
	lower string // Text + Path 的小写，搜索直接比对
	From  int
	To    int
}

// netLogBodyLine 是一条逻辑行（排版后的一行）：值在文本里的起点 valueAt，
// 以及这颗节点覆盖的逻辑行区间 from..to。
type netLogBodyLine struct {
	text    string
	path    string
	valueAt int
	indent  int
	from    int
	to      int
}

// netLogBodyView 是一段正文切好的查看器数据。rows 是显示行（长行已再切段），
// logical 是排版好的逻辑行；复制按逻辑行拼，切段不会往 JSON 里塞多余的换行。
type netLogBodyView struct {
	rows    []netLogBodyRow
	logical []netLogBodyLine
	isJSON  bool

	// 命中的缓存：几千行的正文逐帧全文扫一遍要十几毫秒，查询没变就直接用
	// 上一次的结果；正文变了会重建整个 view，缓存自然失效。
	hitQuery  string
	hitRows   []int
	hitMask   []bool
	hitCached bool
}

// buildNetLogBody 把正文切成查看器数据：像 JSON 的按结构一行一个节点排，
// 其余按换行切（SSE 事件流、HTML 之类）。
func buildNetLogBody(body string) *netLogBodyView {
	if trimmed := strings.TrimSpace(body); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if logical := netJSONLogicalLines(body); len(logical) > 0 {
			return newNetLogBodyView(logical, true)
		}
	}
	return newNetLogBodyView(netPlainLogicalLines(body), false)
}

func newNetLogBodyView(logical []netLogBodyLine, isJSON bool) *netLogBodyView {
	v := &netLogBodyView{logical: logical, isJSON: isJSON}
	for _, ln := range logical {
		lowerPath := strings.ToLower(ln.path)
		for _, chunk := range netSplitRow(ln.text, netLogBodyRowChars) {
			v.rows = append(v.rows, netLogBodyRow{
				Text:  chunk,
				Path:  ln.path,
				lower: strings.ToLower(chunk) + " " + lowerPath,
				From:  ln.from,
				To:    ln.to,
			})
		}
	}
	return v
}

// block 把 from..to 这段逻辑行拼成可直接粘走的 JSON：去掉「"key": 」前缀与
// 公共缩进，粘到编辑器里就是一段规规矩矩的 JSON。
func (v *netLogBodyView) block(from, to int) string {
	if from < 0 || to >= len(v.logical) || from > to {
		return ""
	}
	base := v.logical[from].indent
	parts := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		ln := v.logical[i]
		text := ln.text
		switch {
		case i == from:
			if ln.valueAt <= len(text) {
				text = text[ln.valueAt:]
			}
		case base > 0 && len(text) >= base:
			text = text[base:]
		}
		parts = append(parts, text)
	}
	// 末行的逗号只是为了画面像 JSON：复制出去的这段自己就是完整的值。
	last := len(parts) - 1
	parts[last] = strings.TrimSuffix(parts[last], ",")
	return strings.Join(parts, "\n")
}

// hits 返回命中查询的显示行下标：搜键名、值、路径都算命中。
func (v *netLogBodyView) hits(query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	if v.hitCached && q == v.hitQuery {
		return v.hitRows
	}
	var out []int
	mask := make([]bool, len(v.rows))
	if q != "" {
		for i := range v.rows {
			if strings.Contains(v.rows[i].lower, q) {
				out = append(out, i)
				mask[i] = true
			}
		}
	}
	v.hitQuery, v.hitRows, v.hitMask, v.hitCached = q, out, mask, true
	return out
}

// netScanString 从 body[i]（左引号）扫到闭合引号之后，返回结束下标；被截断
// 的字符串扫到末尾为止。
func netScanString(body string, i int) int {
	for j := i + 1; j < len(body); j++ {
		switch body[j] {
		case '\\':
			j++ // 跳过被转义的字符
		case '"':
			return j + 1
		}
	}
	return len(body)
}

// netCommaAhead 从 i 起跳过空白找逗号，返回它的下标；没有就 -1。显示要留
// 逗号（看起来才像 JSON），复制时再由 block 剪掉行尾那个。
func netCommaAhead(body string, i int) int {
	for ; i < len(body); i++ {
		switch body[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case ',':
			return i
		default:
			return -1
		}
	}
	return -1
}

// netColonAhead 判断从 i 起跳过空白后是不是冒号：是的话前面的字符串是键。
func netColonAhead(body string, i int) bool {
	for ; i < len(body); i++ {
		switch body[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case ':':
			return true
		default:
			return false
		}
	}
	return false
}

// netJSONLogicalLines 把 JSON 排成一行一个节点。它不校验内容，被截断的正文
// 也能排；没有闭括号的容器，节点区间一直到末尾。
func netJSONLogicalLines(body string) []netLogBodyLine {
	type frame struct {
		line     int    // 开括号所在逻辑行
		object   bool   //
		path     string // 这个容器的路径
		key      string // 对象里待落盘的键（带引号）
		index    int    // 数组里的下一个下标
		children int    // 已写入的子节点数：0 表示空容器
	}
	var (
		lines []netLogBodyLine
		stack []*frame
	)
	top := func() *frame {
		if len(stack) == 0 {
			return nil
		}
		return stack[len(stack)-1]
	}
	push := func(depth int, text, path string, valueAt int) int {
		indent := depth * len(netLogBodyIndent)
		idx := len(lines)
		lines = append(lines, netLogBodyLine{
			text:    strings.Repeat(netLogBodyIndent, depth) + text,
			path:    path,
			valueAt: indent + valueAt,
			indent:  indent,
			from:    idx,
			to:      idx,
		})
		return idx
	}
	// takePrefix 取出这个值所属的键 / 下标：返回要写在值前面的文本、值路径、
	// 以及前缀长度（复制节点时跳掉它，只留值本身）。
	takePrefix := func() (string, string, int) {
		f := top()
		if f == nil {
			return "", "$", 0
		}
		if f.object {
			if f.key == "" {
				return "", f.path, 0
			}
			key := f.key
			f.key = ""
			return key + ": ", f.path + "." + netUnquoteKey(key), len(key) + 2
		}
		path := f.path + "[" + strconv.Itoa(f.index) + "]"
		f.index++
		return "", path, 0
	}
	child := func() {
		if f := top(); f != nil {
			f.children++
		}
	}

	depth := 0
	for i := 0; i < len(body); i++ {
		switch ch := body[i]; ch {
		case ' ', '\t', '\r', '\n', ':', ',':
			continue
		case '{', '[':
			prefix, path, off := takePrefix()
			child()
			line := push(depth, prefix+string(ch), path, off)
			stack = append(stack, &frame{line: line, object: ch == '{', path: path})
			depth++
		case '}', ']':
			f := top()
			if f == nil { // 多出来的闭括号：单独一行，不参与缩进
				push(depth, string(ch), "", 0)
				continue
			}
			stack = stack[:len(stack)-1]
			depth = len(stack)
			closer := f.line
			if f.children == 0 {
				lines[f.line].text += string(ch) // 空容器接在开括号后面
			} else {
				closer = push(depth, string(ch), "", 0)
			}
			lines[f.line].to = closer
			lines[closer].from = f.line // 点闭括号也复制整块
			if k := netCommaAhead(body, i+1); k >= 0 {
				lines[closer].text += ","
				i = k
			}
		case '"':
			end := netScanString(body, i)
			raw := body[i:end]
			i = end - 1
			if f := top(); f != nil && f.object && netColonAhead(body, end) {
				f.key = raw
				continue
			}
			prefix, path, off := takePrefix()
			child()
			line := push(depth, prefix+raw, path, off)
			if k := netCommaAhead(body, end); k >= 0 {
				lines[line].text += ","
				i = k
			}
		default:
			end := i
			for end < len(body) {
				c := body[end]
				if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
					break
				}
				end++
			}
			raw := body[i:end]
			i = end - 1
			prefix, path, off := takePrefix()
			child()
			line := push(depth, prefix+raw, path, off)
			if k := netCommaAhead(body, end); k >= 0 {
				lines[line].text += ","
				i = k
			}
		}
	}
	// 截断的正文：没有闭括号的容器，节点区间一直到末尾。
	for _, f := range stack {
		if f.line < len(lines) {
			lines[f.line].to = len(lines) - 1
		}
	}
	return lines
}

// netUnquoteKey 去掉键两侧的引号，拼路径用；转义的引号原样保留。
func netUnquoteKey(key string) string {
	if len(key) >= 2 && key[0] == '"' && key[len(key)-1] == '"' {
		return key[1 : len(key)-1]
	}
	return key
}

// netPlainLogicalLines 把非 JSON 正文按换行切成逻辑行。
func netPlainLogicalLines(body string) []netLogBodyLine {
	var out []netLogBodyLine
	for _, raw := range strings.Split(body, "\n") {
		idx := len(out)
		out = append(out, netLogBodyLine{
			text: strings.TrimSuffix(raw, "\r"),
			from: idx,
			to:   idx,
		})
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1].text) == "" {
		out = out[:len(out)-1]
	}
	return out
}

// netSplitRow 把一行切成长度不超过 max 的几段，按 UTF-8 字符边界与空格断开。
func netSplitRow(s string, max int) []string {
	if len(s) <= max {
		return []string{s}
	}
	var out []string
	for len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 { // 理论上不会发生：退化成按字节切
			cut = max
		}
		if i := strings.LastIndexByte(s[:cut], ' '); i > cut/2 {
			cut = i + 1
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

/* ------------------------------------------------------------------
   详情区里的响应体一块
---------------------------------------------------------------- */

// netLogBody 取当前条目的查看器数据，按条目 ID 与正文长度缓存：切一次几千
// 行的结构不便宜，每帧重切没必要；正文还在流式增长时长度会变，自然重切。
func (a *app) netLogBody(e *netEntry) *netLogBodyView {
	if e == nil || e.RespBody == "" {
		return nil
	}
	if a.netLogBodyCache != nil && a.netLogBodyCacheID == e.ID &&
		a.netLogBodyCacheLen == len(e.RespBody) {
		return a.netLogBodyCache
	}
	a.netLogBodyCache = buildNetLogBody(e.RespBody)
	a.netLogBodyCacheID = e.ID
	a.netLogBodyCacheLen = len(e.RespBody)
	// 换条目 / 正文变了：搜索词与滚动位置归零。
	a.netLogBodyQuery = ""
	a.netLogBodyLastQuery = ""
	a.netLogBodySel = 0
	a.netLogBodyList = ui.ListState{}
	return a.netLogBodyCache
}

// netLogBodySection 画「响应体」整块：搜索工具栏 + 虚拟列表。工具栏上的计数
// 与上下按钮都在命中列表上走，跳转用列表的 ScrollTo，不重建整块。
func (a *app) netLogBodySection(c *ui.Context, e *netEntry) {
	v := a.netLogBody(e)
	if v == nil || len(v.rows) == 0 {
		return
	}
	t := c.Theme()
	hits := v.hits(a.netLogBodyQuery)
	if a.netLogBodySel >= len(hits) {
		a.netLogBodySel = 0
	}
	// 输入变了就跳到第一个命中，不必再去点「下一个」。列表还没排过版时
	// （第一帧、刚换条目）跳不了，等用户下一次输入或点按钮再跳。
	if a.netLogBodyQuery != a.netLogBodyLastQuery {
		a.netLogBodyLastQuery = a.netLogBodyQuery
		a.netLogBodySel = 0
		if _, last := a.netLogBodyList.Visible(); last > 0 && len(hits) > 0 {
			a.netLogBodyList.ScrollTo(hits[0], ui.Start)
		}
	}
	hot := v.hitMask
	current := -1
	if len(hits) > 0 {
		current = hits[a.netLogBodySel]
	}

	ui.Column(c).FillWidth().Gap(6).Children(func() {
		a.netSectionTitle(c, "响应体", 0)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c, &a.netLogBodyQuery, field.InputProps{
					Size:        lobetheme.Small,
					Placeholder: "搜索键名、值或路径",
				}).Label("搜索响应体").Grow(1).MinWidth(0)
			})
			display.Text(c, netLogHitsText(a.netLogBodyQuery, len(hits), a.netLogBodySel),
				display.TextProps{FontSize: 11, Rows: 1}).TextColor(t.TextMuted).Shrink(0)
			if action.Button(c, "上一个", action.ButtonProps{Size: lobetheme.Small}).
				Disabled(len(hits) == 0).Clicked() {
				a.netLogBodyStep(hits, -1)
			}
			if action.Button(c, "下一个", action.ButtonProps{Size: lobetheme.Small}).
				Disabled(len(hits) == 0).Clicked() {
				a.netLogBodyStep(hits, 1)
			}
		})
		display.Text(c, netLogBodyHint(v), display.TextProps{FontSize: 11, Rows: 1}).
			TextColor(t.TextMuted)
		a.netLogBodyList.Key = func(i int) any {
			if i >= 0 && i < len(v.rows) {
				return fmt.Sprintf("%d/%d/%d", v.rows[i].From, v.rows[i].To, i)
			}
			return i
		}
		ui.List(c, &a.netLogBodyList, len(v.rows), func(i int) {
			hit := i < len(hot) && hot[i]
			a.netLogBodyRow(c, v, i, hit, i == current)
		}).FillWidth().Height(netLogBodyPaneHeight)
	})
}

// netLogBodyRow 画查看器的一行：命中行浅黄底，当前命中更深一档；点行把这条
// 节点的 JSON 拷进剪贴板。
func (a *app) netLogBodyRow(c *ui.Context, v *netLogBodyView, i int, hit, current bool) {
	t := c.Theme()
	tk := lobetheme.TokensOf(c)
	row := v.rows[i]
	el := popupSurface(c, true).FillWidth().Padding(1, 8)
	switch {
	case current:
		el.Background(tk.WarningFillTertiary)
	case hit:
		el.Background(tk.WarningFillQuaternary)
	}
	el.Children(func() {
		display.Text(c, row.Text, display.TextProps{FontSize: 11, Rows: 1, Code: true}).
			TextColor(t.Text).Grow(1).MinWidth(0)
	})
	el.OnClick(func() {
		a.copyNetValue(c, v.block(row.From, row.To), "已复制 "+netLogNodeLabel(row.Path))
	})
}

// netLogBodyStep 在命中之间循环跳转，并把列表滚到那一行。
func (a *app) netLogBodyStep(hits []int, delta int) {
	if len(hits) == 0 {
		return
	}
	a.netLogBodySel = (a.netLogBodySel + delta + len(hits)) % len(hits)
	a.netLogBodyList.ScrollTo(hits[a.netLogBodySel], ui.Start)
}

// netLogHitsText 是搜索框右边的计数：没输入时留空，没命中写「无匹配」。
func netLogHitsText(query string, hits, sel int) string {
	if strings.TrimSpace(query) == "" {
		return ""
	}
	if hits == 0 {
		return "无匹配"
	}
	return strconv.Itoa(sel+1) + "/" + strconv.Itoa(hits) + " 处"
}

// netLogBodyHint 是查看器上方的一句用法：点行能复制什么、一共多少行。
func netLogBodyHint(v *netLogBodyView) string {
	lines := "共 " + strconv.Itoa(len(v.logical)) + " 行"
	if v.isJSON {
		return "点任意一行复制该节点的 JSON（" + lines + "）"
	}
	return "点任意一行复制这一行（" + lines + "）"
}

// netLogNodeLabel 把节点路径写成给人看的短名字，用在「已复制 …」提示里。
func netLogNodeLabel(path string) string {
	path = strings.TrimPrefix(path, "$.")
	if path == "" || path == "$" {
		return "整段正文"
	}
	return path
}
