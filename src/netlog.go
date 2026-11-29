package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ------------------------------------------------------------------
   全局网络请求记录器（网络调试窗口的数据来源）
---------------------------------------------------------------- */

// 每个窗口发出的 HTTP 请求都经过 proxyManager 的共享 transport。
// netRecorder 在这层 transport 外再包一层 netLogTransport：请求发出时记下
// 方法、地址、请求头与请求体，响应回来后记下状态码、响应头，并在响应体被
// 读完时顺手截一段。所有记录放在进程级的环形缓冲里，网络调试窗口（见
// netlog_ui.go）随时取快照展示，类似 Chrome DevTools 的 Network 面板。
//
// 记录器只在网络调试窗口打开期间工作（见 netlog_ui.go）：关窗即停记并清空
// 缓冲，平时不记录任何请求——不开窗时不占内存，也不把请求与响应正文留在
// 进程里。诊断包里的网络记录同样只有开过窗的那段时间有内容。记录上限与回收
// 保证内存有界：最多 netLogMaxEntries 条，每条最多记 netLogMaxBody 字节的
// 请求 / 响应体，全部正文合计不超过 netLogBodyBudget。

const (
	// netLogMaxEntries 是环形缓冲的条数上限。超出后丢最旧的记录。
	netLogMaxEntries = 800
	// netLogMaxBody 是单条记录里请求体 / 响应体各自的最大字节数。列表与详情
	// 接口整包（含一百条评论）通常在这个量级以内，所以调试窗口默认看到的是
	// 完整正文；真超出的才截断并打标记。
	netLogMaxBody = 256 << 10
	// netLogBodyBudget 是缓冲里所有条目请求体 + 响应体正文的合计上限。超出
	// 后从最旧的条目开始回收正文（记录本身保留），内存不随请求量增长。
	netLogBodyBudget = 16 << 20
)

// netLogKind 是请求的分类，供调试窗口的过滤芯片使用。按「这行流量是谁的」
// 划分：2Libra 开放 API、图片（上传与下载）、其余（更新检查、第三方图床等）。
const (
	netLogKindAPI = iota
	netLogKindImage
	netLogKindOther
)

// netHeader 是调试窗口里展示的一行头：键 + 值。敏感头的值在记录时就脱敏。
type netHeader struct {
	Key   string
	Value string
}

// netEntry 是一次 HTTP 交互的完整记录。Done 为 false 时表示响应体还没读完
// （或 SSE 这类长连接还在流式传输），界面显示「进行中 / 流式」。
type netEntry struct {
	ID     int
	Start  time.Time
	Method string
	URL    string

	ReqHeaders       []netHeader
	ReqBody          string
	ReqBodyTruncated bool
	ReqBodyNote      string // 二进制等不适合展示的请求体说明

	Status      int // 0 表示没拿到 HTTP 响应（连接失败等）
	RespHeaders []netHeader
	RespCT      string // 响应 Content-Type，用于分类与展示判断
	RespBody    string
	RespSize    int // 实际读到的响应体字节数；截断时它大于 len(RespBody)
	RespTrunc   bool
	RespNote    string

	Elapsed time.Duration
	Err     string
	Done    bool
	Stream  bool // SSE 等长连接：响应体边流边记

	// evicted 表示这条已被挤出环形缓冲。收回来的正文不再计量，晚到的
	// 写入也直接丢掉，免得预算被看不见的记录吃掉。由记录器的锁保护。
	evicted bool
}

// kind 返回这条记录的分类。响应头还没回来时先按 URL 猜：2Libra 的请求
// 立刻归为 API，其余等 Content-Type 到了再修正。
func (e *netEntry) kind() int {
	if strings.Contains(e.URL, "2libra.com") {
		return netLogKindAPI
	}
	ct := e.RespCT
	if ct == "" && !e.Done && e.Status == 0 {
		return netLogKindOther // 还没响应：先归「其他」，头到了再修正
	}
	ct = strings.ToLower(ct)
	switch {
	case strings.HasPrefix(ct, "image/"):
		return netLogKindImage
	default:
		return netLogKindOther
	}
}

// uiKind 返回过滤芯片用的下标：与 netLogKindLabels 对齐（0 全部 / 1 2Libra /
// 2 图片 / 3 其他）。条目本身永远不会是「全部」，所以不做那个映射。
func (e *netEntry) uiKind() int {
	switch e.kind() {
	case netLogKindAPI:
		return 1
	case netLogKindImage:
		return 2
	default:
		return 3
	}
}

// failed 报告这条请求是不是一眼要看出的问题行：连接失败或 4xx / 5xx。
func (e *netEntry) failed() bool {
	return e.Err != "" || e.Status >= 400
}

// netRecorder 是进程级的请求记录缓冲。挂在 proxyManager 上（appDeps 共享
// 同一个 proxyManager），因此所有窗口的请求都记进同一份。
type netRecorder struct {
	mu      sync.Mutex
	entries []*netEntry
	seq     int
	// recording 表示网络调试窗口开着：只有这时才记录。关窗即停记并清空，
	// 平时应用发出的请求完全不经过记录逻辑。
	recording bool
	paused    bool
	watch     []func() // 新记录 / 记录完成时通知（供调试窗口刷新）
	// bodyBytes 是缓冲里全部条目正文的字节合计，用于执行 netLogBodyBudget。
	bodyBytes int64
}

func newNetRecorder() *netRecorder {
	return &netRecorder{}
}

// active 报告当前是否应该记录。没开窗或暂停时请求照发，只是不再写进缓冲。
func (r *netRecorder) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording && !r.paused
}

// SetRecording 是网络调试窗口的开关：开窗开始记录，关窗停记、清掉暂停状态
// 并释放缓冲。停记时已有记录一并丢掉——窗口都关了，留着既没人看又占内存。
func (r *netRecorder) SetRecording(recording bool) {
	r.mu.Lock()
	r.recording = recording
	if !recording {
		r.paused = false // 暂停是窗口内的临时状态，不带进下一次开窗
		r.clearLocked()
	}
	r.mu.Unlock()
}

// Recording 报告记录器是否处于开窗记录状态。
func (r *netRecorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

// SetPaused 暂停 / 恢复记录。
func (r *netRecorder) SetPaused(paused bool) {
	r.mu.Lock()
	r.paused = paused
	r.mu.Unlock()
}

func (r *netRecorder) Paused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused
}

// Clear 清空缓冲。已选中的条目由界面自己处理（按 ID 找不到就取消选中）。
func (r *netRecorder) Clear() {
	r.mu.Lock()
	r.clearLocked()
	r.mu.Unlock()
}

// clearLocked 清空缓冲并释放正文预算。条目一律标成 evicted：还在路上的响应
// 晚到时不再写回缓冲，预算也不会被看不见的记录吃掉。
func (r *netRecorder) clearLocked() {
	for _, e := range r.entries {
		e.evicted = true
	}
	r.entries = nil
	r.bodyBytes = 0
}

// Snapshot 返回当前缓冲的浅拷贝（按时间先后）。界面每帧重新取，条目本身
// 还会在响应体读完时继续补全，无需深拷贝。
func (r *netRecorder) Snapshot() []*netEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*netEntry, len(r.entries))
	copy(out, r.entries)
	return out
}

// snapshotForExport 供诊断包导出：在锁内把每条记录按值复制（响应体读完时
// 后台还会补字段，不能把 *netEntry 交给后台）。头切片也另存一份。
func (r *netRecorder) snapshotForExport() []netEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]netEntry, len(r.entries))
	for i, e := range r.entries {
		out[i] = *e
		out[i].ReqHeaders = append([]netHeader(nil), e.ReqHeaders...)
		out[i].RespHeaders = append([]netHeader(nil), e.RespHeaders...)
	}
	return out
}

// ByID 按 ID 找一条记录；找不到（已被清空或挤掉）返回 nil。
func (r *netRecorder) ByID(id int) *netEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if e.ID == id {
			return e
		}
	}
	return nil
}

// Count 返回当前缓冲里的条数。
func (r *netRecorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// addWatcher 注册一个新记录到达 / 记录完成时的回调，返回反注册函数。
// 回调在任意的网络协程里触发，收到通知的界面自己把刷新挪回主线程。
func (r *netRecorder) addWatcher(fn func()) (remove func()) {
	r.mu.Lock()
	r.watch = append(r.watch, fn)
	last := len(r.watch) - 1
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			if last < len(r.watch) {
				r.watch[last] = nil
			}
			r.mu.Unlock()
		})
	}
}

// notify 把回调拷出来在锁外调用，避免回调里再进记录器时死锁。
func (r *netRecorder) notify() {
	r.mu.Lock()
	fns := make([]func(), 0, len(r.watch))
	for _, fn := range r.watch {
		if fn != nil {
			fns = append(fns, fn)
		}
	}
	r.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// append 把新记录放进缓冲，必要时挤掉最旧的，然后通知界面。被挤掉的记录
// 若还带着正文，一并从正文预算里扣掉；新记录的请求体也计入预算。
func (r *netRecorder) append(e *netEntry) {
	r.mu.Lock()
	if !r.recording || r.paused {
		// 记录刚刚被关掉或暂停（请求已经出发了）：这条不留在缓冲里，
		// 晚到的响应也因为 evicted 不再占预算。
		e.evicted = true
		r.mu.Unlock()
		return
	}
	r.seq++
	e.ID = r.seq
	r.entries = append(r.entries, e)
	r.bodyBytes += int64(len(e.ReqBody))
	if over := len(r.entries) - netLogMaxEntries; over > 0 {
		for _, old := range r.entries[:over] {
			r.bodyBytes -= int64(len(old.ReqBody) + len(old.RespBody))
			old.evicted = true
		}
		r.entries = r.entries[over:]
	}
	r.mu.Unlock()
	r.notify()
}

// storeBody 把读到的一段正文写进记录。同一条可能被写入多次（流式收尾、
// 读完又补一次关闭），所以先扣掉旧值再按新值计量。写完检查正文总预算，
// 超出就从最旧的条目开始回收。
func (r *netRecorder) storeBody(e *netEntry, body string, truncated bool, size int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.evicted {
		return // 已经被挤出缓冲：界面看不到它，不再占预算
	}
	r.bodyBytes -= int64(len(e.RespBody))
	e.RespBody = body
	e.RespSize = size
	e.RespTrunc = truncated
	if truncated {
		e.RespNote = "响应体超过 " + netHumanSize(netLogMaxBody) + "，已截断"
	}
	r.bodyBytes += int64(len(body))
	r.trimBodiesLocked(e)
}

// trimBodiesLocked 在正文总量超预算时，从最旧的条目开始丢正文。正在写的
// 这一条（keep）不丢；被丢的正文用 note 说明，界面不会凭空少一块。
func (r *netRecorder) trimBodiesLocked(keep *netEntry) {
	for _, e := range r.entries {
		if r.bodyBytes <= netLogBodyBudget {
			return
		}
		if e == keep {
			continue
		}
		if e.ReqBody != "" {
			r.bodyBytes -= int64(len(e.ReqBody))
			e.ReqBody = ""
			e.ReqBodyNote = "请求体已回收以控制内存，需要时清空列表后重发这个请求"
		}
		if e.RespBody != "" {
			r.bodyBytes -= int64(len(e.RespBody))
			e.RespBody = ""
			e.RespTrunc = false
			e.RespNote = "正文已回收（只保留最近 " + netHumanSize(netLogBodyBudget) +
				" 的正文），需要时清空列表后重发这个请求"
		}
	}
}

// finish 补全耗时与完成标记，然后通知界面刷新这一条。
func (r *netRecorder) finish(e *netEntry) {
	if e.Done {
		return
	}
	e.Done = true
	e.Elapsed = time.Since(e.Start)
	r.notify()
}

// begin 在请求发出前记下方法、地址、请求头与请求体。请求体最多读
// netLogMaxBody 字节，剩下的照常交给 transport 发出去，请求内容不受影响。
func (r *netRecorder) begin(req *http.Request) *netEntry {
	e := &netEntry{
		Start:  time.Now(),
		Method: req.Method,
		URL:    req.URL.String(),
	}
	for k, vv := range req.Header {
		for _, v := range vv {
			e.ReqHeaders = append(e.ReqHeaders, netHeader{Key: k, Value: netRedactHeader(k, v)})
		}
	}
	sort.Slice(e.ReqHeaders, func(i, j int) bool { return e.ReqHeaders[i].Key < e.ReqHeaders[j].Key })

	if req.Body != nil && !netBinaryCT(req.Header.Get("Content-Type")) {
		head, _ := io.ReadAll(io.LimitReader(req.Body, netLogMaxBody+1))
		e.ReqBodyTruncated = len(head) > netLogMaxBody
		e.ReqBody = string(head)
		if e.ReqBodyTruncated {
			// 只展示前 netLogMaxBody 字节；读出来的整段（含多读的那 1 字节）
			// 必须原样还回流里，否则 transport 发出的内容比 ContentLength
			// 少一个字节，服务端会报 body length 不符。
			e.ReqBody = string(head[:netLogMaxBody])
		}
		// 读过的部分还回去，未读部分留在原 Body 里，transport 拿到的流完整。
		req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), req.Body))
	} else if req.Body != nil {
		e.ReqBodyNote = "二进制请求体，不在调试窗口里展示"
	}
	r.append(e)
	return e
}

// header 记下响应头与传输错误。响应体交给 captureBody 边读边记；
// 二进制或错误响应在这里直接收尾。
func (r *netRecorder) header(e *netEntry, resp *http.Response, err error) {
	if err != nil {
		e.Err = err.Error()
		r.finish(e)
		return
	}
	e.Status = resp.StatusCode
	e.RespCT = resp.Header.Get("Content-Type")
	for k, vv := range resp.Header {
		for _, v := range vv {
			e.RespHeaders = append(e.RespHeaders, netHeader{Key: k, Value: netRedactHeader(k, v)})
		}
	}
	sort.Slice(e.RespHeaders, func(i, j int) bool { return e.RespHeaders[i].Key < e.RespHeaders[j].Key })
	ct := strings.ToLower(e.RespCT)
	if strings.HasPrefix(ct, "image/") {
		e.RespNote = "图片内容，不在调试窗口里展示"
		r.finish(e)
	} else if strings.HasPrefix(ct, "text/event-stream") {
		// 通知长连接：响应体是持续到达的事件流，边流边记，关闭时才收尾。
		e.Stream = true
	}
}

// captureBody 把响应体包一层边读边记的流：读到 netLogMaxBody 为止，读完
// 或关闭时收尾。调用方拿到的响应体内容与关闭语义不变。
func (r *netRecorder) captureBody(inner io.ReadCloser, e *netEntry) io.ReadCloser {
	return &netLogBody{inner: inner, rec: r, e: e}
}

type netLogBody struct {
	inner io.ReadCloser
	rec   *netRecorder
	e     *netEntry
	buf   bytes.Buffer
	full  bool
	total int // 实际读到的总字节数，用来告诉界面「共多大」
}

func (b *netLogBody) Read(p []byte) (int, error) {
	n, err := b.inner.Read(p)
	if n > 0 {
		b.total += n
		if room := netLogMaxBody - b.buf.Len(); room > 0 {
			take := n
			if take > room {
				take = room
			}
			b.buf.Write(p[:take])
			if b.buf.Len() >= netLogMaxBody && n > take {
				b.full = true
			}
		} else {
			b.full = true
		}
	}
	if err != nil {
		// EOF 或读失败都表示这一段读完了：立刻落库，不等 Close——有些调用方
		// 拿到 err 就直接返回，不关 body。
		b.store()
		b.rec.finish(b.e)
	}
	return n, err
}

func (b *netLogBody) Close() error {
	err := b.inner.Close()
	if !b.e.Done {
		b.store()
		b.rec.finish(b.e)
	}
	return err
}

func (b *netLogBody) store() {
	b.rec.storeBody(b.e, b.buf.String(), b.full, b.total)
}

// netHumanSize 把字节数写成给界面看的短文本。
func netHumanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// netLogMarkerKey 是请求 context 上的标记：经过记录 transport 的请求都带着
// 它。共享 transport 内部解析代理时会调 proxyFor，靠这个标记认出「已经记过」
// 的请求，不给它记第二条。
type netLogMarkerKey struct{}

// netLogTransport 把共享 transport 包一层：发出前记请求，回来后记响应。它同时
// 是网络状态机的探针——连接类失败上报一次（触发断网确认），确认离线后拦下后续
// 请求，让全应用各种退避重试都停下来（见 netstatus.go）。
type netLogTransport struct {
	inner  http.RoundTripper
	rec    *netRecorder
	status *networkStatus
}

func (t *netLogTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// 离线期间不再把请求发到网络：没有请求就没有重试，弹窗被关掉后用户再
	// 触发请求时借 nudge 把它顶回来。
	if t.status != nil && t.status.isOffline() {
		t.status.nudge()
		return nil, errOffline
	}
	if !t.rec.active() {
		resp, err := t.inner.RoundTrip(req)
		if err != nil && t.status != nil {
			t.status.reportFailure(err)
		}
		return resp, err
	}
	// 先打标记再往下传：共享 transport 内部解析代理时会调 proxyFor，靠标记
	// 区分「这个请求已经记过」，不给它补第二条。
	marked := req.WithContext(context.WithValue(req.Context(), netLogMarkerKey{}, true))
	e := t.rec.begin(marked)
	resp, err := t.inner.RoundTrip(marked)
	if err != nil && t.status != nil {
		t.status.reportFailure(err)
	}
	t.rec.header(e, resp, err)
	if err != nil || resp == nil {
		return resp, err
	}
	if e.Done { // 图片等二进制响应：头与说明已记完，原样返回
		return resp, nil
	}
	resp.Body = t.rec.captureBody(resp.Body, e)
	return resp, nil
}

// noteUnwrapped 给绕不进记录层的出口（更新插件用的 netproxy 共享单例等）
// 补一条仅请求侧的记录：没有标记说明这个请求不是 netLogTransport 发的。
// 状态码与响应体拿不到，界面会注明原因。
func (r *netRecorder) noteUnwrapped(req *http.Request) {
	if !r.active() {
		return
	}
	if req.Context().Value(netLogMarkerKey{}) == true {
		return // 已经由 netLogTransport 记过
	}
	if req.URL.Host == "" {
		return
	}
	e := r.begin(req)
	e.RespNote = "该请求走进程级默认出口（如更新插件内部客户端），未接入记录层，状态与响应体未知"
	r.finish(e)
}

// netRedactHeader 把敏感头的值替换成截短 + 长度说明：调试窗口是给人看请求
// 形状的，不把登录令牌整段摊在屏幕上。
func netRedactHeader(k, v string) string {
	switch strings.ToLower(k) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie":
		if len(v) > 16 {
			return v[:12] + "…（已隐藏，共 " + strconv.Itoa(len(v)) + " 字符）"
		}
		return "（已隐藏）"
	}
	return v
}

// netBinaryCT 判断请求体是不是不适合当文本展示的二进制类型。
func netBinaryCT(ct string) bool {
	ct = strings.ToLower(ct)
	for _, prefix := range []string{"image/", "audio/", "video/", "application/octet-stream", "multipart/form-data"} {
		if strings.HasPrefix(ct, prefix) {
			return true
		}
	}
	return false
}
