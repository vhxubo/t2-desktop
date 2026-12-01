package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 盲盒延期：只读报价 + 用户确认后的扣费请求。
//
//	GET  /v1/pandora/extend-cost?box_instance_id=...  scope read:economy，需开通
//	POST /v1/pandora/extend                          scope write:economy，需开通 🔑
//
// 报价按查询时的事件状态实时算，不扣币也不改状态。只在「抽到盒子」和
// 「重新进入潘多拉弹窗」时各查一次；点「延期」只进确认，不再发只读请求。
// 未开通时只在卡片里降级说明，不弹授权。两次请求之间事件可能变化，界面用
// 报价征询确认，真正扣多少以 extend 响应里的 cost 为准。
// today 的 active_box_instance_id 指向跨天的生效事件，今天抽到的盒子优先。

const (
	pandoraExtendCostPath = "/v1/pandora/extend-cost"
	pandoraExtendPath     = "/v1/pandora/extend"
)

// pandoraExtendQuote 是 GET /v1/pandora/extend-cost 的解码结果。
type pandoraExtendQuote struct {
	Known       bool
	InstanceID  string
	Cost        float64
	CostKnown   bool
	CanExtend   bool
	Reason      string
	ExpireAt    string
	NewExpireAt string
}

// pandoraExtendResult 是 POST /v1/pandora/extend 的解码结果。文档只保证 cost
// 与 next_cost，其余字段按「认得的用、不认识的忽略」解码。
type pandoraExtendResult struct {
	Status        pandoraStatus
	InstanceID    string
	Cost          float64
	CostKnown     bool
	NextCost      float64
	NextCostKnown bool
	ExpireAt      string
	NewExpireAt   string
	Message       string
}

func decodePandoraExtendQuote(d json.RawMessage) pandoraExtendQuote {
	o := asObject(d)
	if o == nil {
		return pandoraExtendQuote{}
	}
	out := pandoraExtendQuote{
		Known:       o.has("can_extend", "extend_cost", "reason", "expire_at"),
		InstanceID:  o.str("box_instance_id", "boxInstanceId"),
		Reason:      o.str("reason"),
		ExpireAt:    o.str("expire_at", "expireAt"),
		NewExpireAt: o.str("new_expire_at", "newExpireAt"),
	}
	if v, ok := o.boolValue("can_extend", "canExtend"); ok {
		out.CanExtend = v
	}
	// null 必须留成「未知」，不能当 0：确认弹窗只在有明确价格时才出现。
	if v, ok := pandoraExtendNumber(o, "extend_cost", "extendCost"); ok {
		out.Cost, out.CostKnown = v, true
	}
	return out
}

// pandoraExtendNumber 与通用 number 的区别：显式 null 是「没有价格」，不能
// 被 json.Unmarshal 读成 0。文档约定不可延期时 extend_cost 为 null。
func pandoraExtendNumber(o object, keys ...string) (float64, bool) {
	for _, k := range keys {
		raw, ok := o[k]
		if !ok || len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		if v, ok := rawNumber(raw); ok {
			return v, true
		}
	}
	return 0, false
}

func decodePandoraExtendResult(d json.RawMessage) pandoraExtendResult {
	action := decodePandoraAction(d)
	out := pandoraExtendResult{
		Status:    action.Status,
		Cost:      action.Cost,
		CostKnown: action.CostKnown,
		Message:   action.Message,
	}
	o := asObject(d)
	if o == nil {
		return out
	}
	out.InstanceID = o.str("box_instance_id", "boxInstanceId")
	// action 解码器把 null 当成 0；延期响应里 cost 为 null 时不能拿 0 去提示。
	if v, ok := pandoraExtendNumber(o, "cost", "cost_coins", "costCoins", "coin_cost"); ok {
		out.Cost, out.CostKnown = v, true
	} else {
		out.Cost, out.CostKnown = 0, false
	}
	out.ExpireAt = o.str("expire_at", "expireAt")
	out.NewExpireAt = o.str("new_expire_at", "newExpireAt")
	if v, ok := pandoraExtendNumber(o, "next_cost", "nextCost"); ok {
		out.NextCost, out.NextCostKnown = v, true
	}
	return out
}

// pandoraExtendInstanceID 是这次延期要定位的事件：今天抽到且仍在有效期内的
// 盒子优先；没有时用 today 的 active_box_instance_id 定位跨天事件。没有编号
// 时连报价都不能查。
func pandoraExtendInstanceID(st *pandoraState) string {
	if st == nil || !st.status.Known || st.busy != "" {
		return ""
	}
	if st.status.BoxKnown {
		if id := strings.TrimSpace(st.status.Box.InstanceID); id != "" {
			expired := false
			if raw := strings.TrimSpace(st.status.Box.ExpireAt); raw != "" {
				if t, ok := profileTime(raw); ok && !pandoraNow().Before(t) {
					expired = true
				}
			}
			if !expired {
				return id
			}
		}
	}
	return strings.TrimSpace(st.status.ActiveBoxInstanceID)
}

// pandoraExtendQuoteReady 判断报价是否已经能用来征询扣费确认。
func pandoraExtendQuoteReady(q pandoraExtendQuote) bool {
	return q.Known && q.CanExtend && q.CostKnown && q.InstanceID != ""
}

// pandoraCoinsText 保留服务端给的精度：整数不带小数点，避免「300.0000 金币」。
func pandoraCoinsText(n float64) string {
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func pandoraExtendReasonText(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "not_applied":
		return "事件尚未生效，暂时不能延期"
	case "expired":
		return "事件已过期，不能延期"
	case "event_excluded":
		return "这个事件不支持延期"
	case "task_ended":
		return "关联任务已结束，不能延期"
	case "":
		return "这个事件当前不能延期"
	default:
		return "这个事件当前不能延期"
	}
}

func pandoraExtendCostError(err error) string {
	var ae *apiError
	if errors.As(err, &ae) {
		if ae.Code == "insufficient_scope" || ae.Status == http.StatusForbidden {
			return "延期报价未开通，暂时无法延期"
		}
		if ae.Status == http.StatusNotFound {
			return "这个盲盒事件已经不存在"
		}
	}
	return friendlyError(err)
}

// ---- 请求 ----

func (c *Client) fetchPandoraExtendCost(ctx context.Context, instanceID string) (pandoraExtendQuote, error) {
	q := url.Values{}
	q.Set("box_instance_id", instanceID)
	d, err := c.coinGET(ctx, pandoraExtendCostPath, q)
	if err != nil {
		return pandoraExtendQuote{}, err
	}
	return decodePandoraExtendQuote(d), nil
}

// extendPandora 提交一次延期。写端点必须带 Idempotency-Key：同一动作的超时
// 重试沿用同一个键，用户重新点确认则换一个新键。
func (c *Client) extendPandora(ctx context.Context, idempotencyKey, instanceID string) (pandoraExtendResult, error) {
	var out pandoraExtendResult
	payload := map[string]any{"box_instance_id": instanceID}
	_, err := withAuthRetry(c, ctx, func(token string) (struct{}, error) {
		d, err := c.postJSON(ctx, c.base()+pandoraExtendPath, token, idempotencyKey, payload)
		if err != nil {
			return struct{}{}, err
		}
		out = decodePandoraExtendResult(d)
		return struct{}{}, nil
	})
	return out, err
}

// ---- 界面状态 ----

// pandoraExtendState 只在 UI 线程读写；seq 用来丢弃过期的报价结果。
type pandoraExtendState struct {
	loading bool
	busy    bool
	quote   pandoraExtendQuote
	err     string
	confirm bool
	seq     uint64
	// queriedFor 是本次弹窗会话里已经为哪个事件查过报价。抽到盒子后和
	// 重新进入弹窗时各清一次，避免 today 校准把同一事件重复查两遍。
	queriedFor string
}

// ensurePandoraExtendQuoted 在抽到盒子、读取今日状态与重新进入弹窗时调用：
// 有可定位的事件且本次会话还没查过，就只读报价一次。查询不扣币。
func (a *app) ensurePandoraExtendQuoted() {
	st := a.pandora
	if st == nil || st.extend.loading || st.extend.busy || st.busy != "" ||
		!a.auth.loggedIn() {
		return
	}
	instance := pandoraExtendInstanceID(st)
	if instance == "" || st.extend.queriedFor == instance {
		return
	}
	a.loadPandoraExtendCost(instance)
}

// loadPandoraExtendCost 只发只读报价。失败只在卡片里降级说明，不弹授权框，
// 也不影响抽卡状态；「延期」按钮不再走这里。
func (a *app) loadPandoraExtendCost(instance string) {
	st := a.pandora
	if st == nil || st.extend.loading || st.extend.busy || st.busy != "" ||
		!a.auth.loggedIn() || strings.TrimSpace(instance) == "" {
		return
	}
	st.extend.queriedFor = instance
	st.extend.seq++
	seq := st.extend.seq
	st.extend.loading = true
	st.extend.err = ""
	st.extend.quote = pandoraExtendQuote{}
	st.extend.confirm = false
	actor := a.auth.username()
	ctx, cancel := context.WithTimeout(context.Background(), pandoraActionTimeout)
	go func() {
		defer cancel()
		quote, err := a.client.fetchPandoraExtendCost(ctx, instance)
		a.publish(func() {
			if a.pandora != st || st.extend.seq != seq {
				return
			}
			st.extend.loading = false
			// 请求期间换了账号，或事件编号已变：这份报价作废。
			if !a.auth.loggedIn() || a.auth.username() != actor ||
				pandoraExtendInstanceID(st) != instance {
				return
			}
			if err != nil {
				st.extend.err = pandoraExtendCostError(err)
				return
			}
			st.extend.quote = quote
		})
	}()
}

func (a *app) cancelPandoraExtend() {
	if st := a.pandora; st != nil {
		st.extend.confirm = false
	}
}

// submitPandoraExtend 是扣币前的最后一步：只有确认面板里那颗带价格的按钮
// 能走到这里。最终扣费取 extend 响应的 cost，报价仅用于征询。
func (a *app) submitPandoraExtend() {
	st := a.pandora
	if st == nil || !st.extend.confirm || st.extend.busy || st.busy != "" {
		return
	}
	quote := st.extend.quote
	if !pandoraExtendQuoteReady(quote) {
		a.toast(toastPandora, "还没拿到延期费用，请稍后再试")
		st.extend.confirm = false
		return
	}
	if !a.auth.loggedIn() {
		a.requestLoginFor(toastPandora, "登录 2Libra 后才能延期盲盒事件。")
		return
	}
	if id := pandoraExtendInstanceID(st); id != "" && id != quote.InstanceID {
		a.toast(toastPandora, "事件已经变化，请重新查询延期费用")
		st.extend.confirm = false
		return
	}
	key := randomURLSafe(24)
	st.extend.busy = true
	actor := a.auth.username()
	ctx, cancel := context.WithTimeout(context.Background(), pandoraActionTimeout)
	go func() {
		defer cancel()
		res, err := a.client.extendPandora(ctx, key, quote.InstanceID)
		a.publish(func() {
			if a.pandora != st {
				return
			}
			st.extend.busy = false
			if !a.auth.loggedIn() || a.auth.username() != actor {
				return
			}
			if err != nil {
				var ae *apiError
				if errors.As(err, &ae) && ae.Code == "conflict" {
					a.toast(toastPandora, "这次延期已经用过了，已重新读取状态")
					st.extend.confirm = false
					a.reloadPandora()
					return
				}
				if a.handleAuthErrorWithScopesFor(toastPandora, err, []string{"write:economy"}) {
					st.extend.confirm = false
					return
				}
				a.toast(toastPandora, friendlyError(err))
				return
			}
			// 报价与扣费之间状态可能变了：展示以响应为准。
			cost := quote.Cost
			if res.CostKnown {
				cost = res.Cost
			}
			st.extend.confirm = false
			st.extend.quote = pandoraExtendQuote{}
			st.extend.err = ""
			st.extend.seq++
			instance := res.InstanceID
			if instance == "" {
				instance = quote.InstanceID
			}
			st.status.ActiveBoxInstanceID = instance
			st.entryStatus.ActiveBoxInstanceID = instance
			newExpire := res.NewExpireAt
			if newExpire == "" {
				newExpire = quote.NewExpireAt
			}
			if newExpire != "" && st.status.BoxKnown && st.status.Box.InstanceID == instance {
				st.status.Box.ExpireAt = newExpire
				st.entryStatus.Box.ExpireAt = newExpire
			}
			msg := fmt.Sprintf("已消耗 %s 金币延期", pandoraCoinsText(cost))
			if newExpire != "" {
				msg += "，有效期至 " + pandoraClock(newExpire)
			}
			a.toast(toastPandora, msg)
			// 服务端可能改了事件与截止时间，重读 today 校准卡片；保留刚
			// 延期的结果，刷新期间不把卡片退回「正在读取」。
			a.loadPandoraStatus()
		})
	}()
}
