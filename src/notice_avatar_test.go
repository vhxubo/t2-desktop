package main

import (
	"bytes"
	"image"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// 系统通知要显示操作者的头像：mygo 的 Image 在 Windows 上是气泡的大图标，
// 不传就一直是应用图标（还带着未读角标）。
func TestNotificationNativeCarriesActorAvatar(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"from_user":{"username":"alice","avatar_url":"https://x/alice.png"},
		"payload":{"postShortId":"abc","postTitle":"社会观察","commentText":"说得对"}
	}`))
	notice := notificationNative(n)
	if notice.Avatar != "https://x/alice.png" {
		t.Errorf("系统通知头像地址 = %q", notice.Avatar)
	}
}

// 表态是聚合事件，from_user 不是唯一操作者：退回第一个表态人的头像。
func TestNotificationNativeReactionAvatar(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"r1","type":"reaction","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"payload":{"postShortId":"abc","relations":[
			{"username":"bob","avatar_url":"https://x/bob.png","emoji":"👍"}
		]}
	}`))
	if notice := notificationNative(n); notice.Avatar != "https://x/bob.png" {
		t.Errorf("表态通知头像 = %q", notice.Avatar)
	}
}

// 没有操作者的消息（系统通知）保持空头像，通知继续用应用图标。
func TestNotificationNativeNoActorHasNoAvatar(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"s1","type":"system","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"payload":{"message":"系统维护通知"}
	}`))
	if notice := notificationNative(n); notice.Avatar != "" || len(notice.Image) > 0 {
		t.Errorf("系统消息不该带头像：%+v", notice)
	}
}

// 头像原图可能是 WebP / 大尺寸照片，通知只收 PNG 或 JPEG：统一重编码成小 PNG。
func TestNoticeAvatarPNGReencodesAndScales(t *testing.T) {
	src := solidPNG(t, 400, 300, marker)
	out, err := noticeAvatarPNG(src)
	if err != nil {
		t.Fatalf("头像编码失败：%v", err)
	}
	img, format, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("通知头像解不开：%v", err)
	}
	if format != "png" {
		t.Errorf("通知头像格式 = %q，期望 png", format)
	}
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w != noticeAvatarSide || h != noticeAvatarSide*3/4 {
		t.Errorf("通知头像尺寸 = %dx%d", w, h)
	}
}

// 缓存里已有这张头像时直接命中，不发请求（headless 测试不碰网络）。
func TestNoticeAvatarImageFromDiskCache(t *testing.T) {
	a := newApp(t.TempDir())
	raw := "https://x/alice.png"
	data := solidPNG(t, 64, 64, marker)
	if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(), data); err != nil {
		t.Fatalf("写入头像缓存失败：%v", err)
	}
	got := a.noticeAvatarImage(raw)
	if len(got) == 0 {
		t.Fatal("缓存命中却没有通知头像")
	}
	if _, format, err := image.Decode(bytes.NewReader(got)); err != nil || format != "png" {
		t.Fatalf("通知头像不是 PNG：format=%q err=%v", format, err)
	}
	if empty := a.noticeAvatarImage(""); empty != nil {
		t.Errorf("没有头像地址时不该有图：%d 字节", len(empty))
	}
}

// 通知头像的下载也是出站请求：必须走配置的代理，不能直连（与 src/proxy_test.go
// 的其它出口用例同一套假代理）。
func TestNoticeAvatarImageUsesConfiguredProxy(t *testing.T) {
	clearProxyEnv(t)
	var hits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(solidPNG(t, 32, 32, marker))
	}))
	defer proxySrv.Close()

	a := newApp(t.TempDir())
	if err := a.proxy.Save(proxyConfig{Mode: proxyManual, URL: proxySrv.URL}); err != nil {
		t.Fatal(err)
	}
	a.autoLoad = true
	if img := a.noticeAvatarImage("http://upstream.invalid/avatar.png"); len(img) == 0 {
		t.Fatal("经代理下载的头像没有转成通知图片")
	}
	if hits.Load() != 1 {
		t.Errorf("代理收到 %d 个请求，期望 1", hits.Load())
	}
}

// showNotices 送达的通知要带上头像图片：平台拿到的是编码好的字节。
func TestShowNoticesAttachesAvatarImage(t *testing.T) {
	a := newApp(t.TempDir())
	raw := "https://x/alice.png"
	if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(),
		solidPNG(t, 64, 64, marker)); err != nil {
		t.Fatalf("写入头像缓存失败：%v", err)
	}
	var shown []nativeNotice
	a.desktop = &desktop{notify: func(n nativeNotice) error {
		shown = append(shown, n)
		return nil
	}}
	a.showNotices([]nativeNotice{{ID: "N1", Title: "新回复", Target: "topic:1", Avatar: raw}})
	if len(shown) != 1 {
		t.Fatalf("送达了 %d 条通知", len(shown))
	}
	if len(shown[0].Image) == 0 {
		t.Fatal("通知没有带上头像图片")
	}
	if _, _, err := image.Decode(bytes.NewReader(shown[0].Image)); err != nil {
		t.Fatalf("通知头像解不开：%v", err)
	}
}
