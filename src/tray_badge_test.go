package main

import (
	"bytes"
	"image/png"
	"reflect"
	"runtime"
	"testing"
)

// 托盘角标文本与标题栏铃铛同源：未登录、关角标、0 条都不画，三位收成 99+。
func TestTrayBadgeText(t *testing.T) {
	d := testBook(t)
	a := &app{auth: d.auth, notificationPrefs: d.notificationPrefs}

	if got := a.trayBadgeText(); got != "" {
		t.Errorf("未登录的角标 = %q，期望空串", got)
	}
	a.auth = addTestAccount(t, d, "jimmy")
	if got := a.trayBadgeText(); got != "" {
		t.Errorf("0 条的角标 = %q，期望空串", got)
	}
	a.unread = 7
	if got := a.trayBadgeText(); got != "7" {
		t.Errorf("7 条的角标 = %q，期望 %q", got, "7")
	}
	a.unread = 100
	if got := a.trayBadgeText(); got != "99+" {
		t.Errorf("100 条的角标 = %q，期望 %q", got, "99+")
	}
	if err := a.notificationPrefs.setBadge(false); err != nil {
		t.Fatalf("关闭角标失败：%v", err)
	}
	if got := a.trayBadgeText(); got != "" {
		t.Errorf("关角标后的角标 = %q，期望空串", got)
	}
	if err := a.notificationPrefs.setBadge(true); err != nil {
		t.Fatalf("打开角标失败：%v", err)
	}
}

// 托盘图标的单独开关只影响图标与菜单栏角标：菜单里的通知项与窗口铃铛仍按
// 总开关显示未读数。
func TestTrayBadgeSwitchOnlyHidesIcon(t *testing.T) {
	d := testBook(t)
	auth := addTestAccount(t, d, "jimmy")
	a := &app{auth: auth, notificationPrefs: d.notificationPrefs, unread: 5}
	d.app = a
	if got := a.trayBadgeText(); got != "5" {
		t.Fatalf("默认托盘角标 = %q，期望 %q", got, "5")
	}
	if err := a.notificationPrefs.setTrayBadge(false); err != nil {
		t.Fatalf("关闭托盘角标失败：%v", err)
	}
	if got := a.trayBadgeText(); got != "" {
		t.Errorf("关掉托盘开关后图标角标 = %q，期望空串", got)
	}
	if got := a.trayMenuBadgeText(); got != "5" {
		t.Errorf("托盘菜单角标 = %q，期望仍显示 %q", got, "5")
	}
	first := d.trayMenu().Items()[0]
	if first.Badge != "5" {
		t.Errorf("托盘菜单的通知项角标 = %q，期望 %q", first.Badge, "5")
	}
	// 总开关关掉后菜单角标也一起隐藏。
	if err := a.notificationPrefs.setBadge(false); err != nil {
		t.Fatalf("关闭总角标失败：%v", err)
	}
	if got := a.trayMenuBadgeText(); got != "" {
		t.Errorf("关总开关后菜单角标 = %q，期望空串", got)
	}
}

// 空角标必须复用原图，不留上一张画了数字的痕迹；有角标时仍是 32×32 PNG，
// 深浅两版各自合成，同一输入每次结果一致。
func TestTrayBadgePNG(t *testing.T) {
	empty, err := trayBadgePNG(false, "")
	if err != nil {
		t.Fatalf("空角标生成失败：%v", err)
	}
	if !bytes.Equal(empty, trayIcons.light) {
		t.Error("空角标没有复用浅色原图")
	}

	for _, dark := range []bool{false, true} {
		base := trayIcons.forDark(dark)
		icon, err := trayBadgePNG(dark, "99+")
		if err != nil {
			t.Fatalf("角标生成失败（深色=%v）：%v", dark, err)
		}
		if bytes.Equal(icon, base) {
			t.Errorf("深色=%v 的角标图与原图相同", dark)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(icon))
		if err != nil {
			t.Fatalf("角标图不是 PNG（深色=%v）：%v", dark, err)
		}
		if cfg.Width != 32 || cfg.Height != 32 {
			t.Errorf("角标图 %dx%d，期望 32x32", cfg.Width, cfg.Height)
		}
		again, err := trayBadgePNG(dark, "99+")
		if err != nil {
			t.Fatalf("二次生成失败：%v", err)
		}
		if !bytes.Equal(icon, again) {
			t.Errorf("深色=%v 同一文本的角标图不一致", dark)
		}
	}
	light, _ := trayBadgePNG(false, "3")
	dark, _ := trayBadgePNG(true, "3")
	if bytes.Equal(light, dark) {
		t.Error("深浅两版的角标图相同")
	}
}

// 状态没变就不碰原生托盘；未读数、角标偏好、外观任一变化都要重画。
// 无头测试用 trayBadgeApply 记录调用，不创建 mygo.Tray。
func TestSyncTrayBadgeOnlyOnChange(t *testing.T) {
	d := testBook(t)
	auth := addTestAccount(t, d, "jimmy")
	a := &app{auth: auth, notificationPrefs: d.notificationPrefs}
	d.app = a
	var calls []struct {
		text string
		dark bool
	}
	d.trayBadgeApply = func(text string, dark bool) {
		calls = append(calls, struct {
			text string
			dark bool
		}{text, dark})
	}

	d.syncTrayBadge(false)
	d.syncTrayBadge(false)
	if len(calls) != 1 || calls[0].text != "" {
		t.Fatalf("未读 0 的调用 = %v，期望一次空角标", calls)
	}

	a.unread = 5
	d.syncTrayBadge(false)
	d.syncTrayBadge(false)
	if len(calls) != 2 || calls[1].text != "5" || calls[1].dark {
		t.Fatalf("未读 5 的调用 = %v，期望一次 (5, 浅色)", calls)
	}

	d.syncTrayBadge(true)
	d.syncTrayBadge(true)
	if len(calls) != 3 || calls[2].text != "5" || !calls[2].dark {
		t.Fatalf("切深色的调用 = %v，期望一次 (5, 深色)", calls)
	}

	if err := a.notificationPrefs.setBadge(false); err != nil {
		t.Fatalf("关闭角标失败：%v", err)
	}
	d.syncTrayBadge(true)
	if len(calls) != 4 || calls[3].text != "" {
		t.Fatalf("关角标的调用 = %v，期望一次空角标", calls)
	}
}

// publish 把后台改的未读数投回主线程，托盘角标跟着更新；通知偏好切换也走
// 同一条路径，不用手动去点托盘。
func TestPublishSyncsTrayBadge(t *testing.T) {
	d := testBook(t)
	auth := addTestAccount(t, d, "jimmy")
	a := &app{auth: auth, notificationPrefs: d.notificationPrefs, desktop: d}
	d.app = a
	var got []string
	d.trayBadgeApply = func(text string, _ bool) { got = append(got, text) }

	a.publish(func() { a.unread = 3 })
	a.publish(func() { a.unread = 0 })
	want := []string{"3", ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("publish 后的角标调用 = %v，期望 %v", got, want)
	}
}

// 平台分支用同一个判定：合成图标的字符串只在非 macOS 出现，macOS 走标题。
func TestTrayBadgePlatformBranch(t *testing.T) {
	if want := runtime.GOOS == "darwin"; trayBadgeUsesTitle() != want {
		t.Errorf("托盘角标平台分支 = %v，期望 %v", trayBadgeUsesTitle(), want)
	}
	if trayBadgeUsesTitle() {
		t.Skip("macOS 的菜单栏标题无法在无头测试里断言")
	}
}
