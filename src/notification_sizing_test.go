package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// 通知窗口标题栏的刷新按钮要比通用小按钮大一圈：标题栏有 46 DIP，旧的
// 24 DIP 图标太容易点偏。
func TestNotificationRefreshButtonSize(t *testing.T) {
	a := testApp(t)
	st := a.tabs[notificationTabIndex()]
	st.loaded = true

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	r, ok := tt.Find("刷新")
	if !ok {
		t.Fatalf("通知标题栏没有刷新按钮：%q", tt.Texts())
	}
	if r.W < 32 || r.H < 32 {
		t.Errorf("通知标题栏刷新按钮太小：%.0fx%.0f，至少 32x32", r.W, r.H)
	}
}

// 快捷回复的输入框不能再只占 24 DIP：那一行旁边就是「取消 / 发送」，目标太矮
// 容易点偏。Middle 尺寸（32 DIP）和同一行的按钮等高，点起来才稳。
func TestNotificationQuickReplyInputHeight(t *testing.T) {
	a := testApp(t)
	if err := a.auth.storeToken(tokenData{
		AccessToken: "tok", TokenType: "Bearer", Username: "jimmy", Scope: "read profile read:me write:comment",
	}); err != nil {
		t.Fatal(err)
	}
	st := a.tabs[notificationTabIndex()]
	n := &notification{ID: "n1"}
	v := notificationView{CanReply: true, ReplyShortID: "abc12345"}

	tt := ui.NewTester(func(c *ui.Context) {
		a.notificationQuickReplyEditor(c, st, n, v)
	}, notifWindowWidth, 120)
	tt.Frame()
	in, ok := tt.Find("快捷回复内容")
	if !ok {
		t.Fatalf("快捷回复输入框没有渲染：%q", tt.Texts())
	}
	send, ok := tt.Access("发送")
	if !ok {
		t.Fatalf("快捷回复没有发送按钮：%q", tt.Texts())
	}
	if in.H < 30 {
		t.Errorf("快捷回复输入框太矮：%.0f DIP，至少 30 DIP", in.H)
	}
	if d := in.H - send.Bounds.H; d < -4 || d > 4 {
		t.Errorf("输入框与发送按钮应接近等高：输入框 %.0f，按钮 %.0f", in.H, send.Bounds.H)
	}
}
