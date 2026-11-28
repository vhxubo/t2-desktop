package main

import (
	"bytes"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// 资料头的大头像点开媒体预览：这里复用正文配图那套大图窗口，一组只有这一
// 张头像，翻页按钮因此不可用。个人中心用 Pro 容器包着头像，点击仍落在整个
// 头像区上。
func TestProfileAvatarOpensViewer(t *testing.T) {
	a := profileWindowApp(t)
	const raw = "https://r2.2libra.com/avatars/jimmy.png"
	a.profile.user.Avatar = raw
	a.profile.user.IsPro = true
	a.images.put(raw, solidBitmap(256, 256, color.RGBA{R: 200, A: 255}))

	tt := ui.NewTester(a.profileWindowView, profileWindowWidth, profileWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("个人中心没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	tt.Frame()

	if a.viewer == nil || !a.viewer.open {
		t.Fatal("点头像没有打开大图预览")
	}
	p, ok := a.viewer.current()
	if !ok || len(a.viewer.group.Items) != 1 {
		t.Fatalf("预览组不是单张头像：%+v", a.viewer.group)
	}
	if p.URL != raw || p.Alt != "jimmy的头像" {
		t.Errorf("预览的头像不对：%+v", p)
	}
}

// 用户资料卡的头像同样点开大图；相对地址按头像的补全规则化成绝对地址，
// 预览里看到的那张与资料头用的是同一份。
func TestUserCardAvatarOpensViewer(t *testing.T) {
	a := userCardTestApp(t)
	const raw = "https://r2.2libra.com/avatars/alice.png"
	a.userCard.user.Avatar = "/avatars/alice.png"
	a.images.put(raw, solidBitmap(200, 200, color.RGBA{G: 200, A: 255}))

	tt := ui.NewTester(a.userCardWindowView, userCardWindowWidth, userCardWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "alice")
	if !ok {
		t.Fatalf("资料卡没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	tt.Frame()

	if a.viewer == nil || !a.viewer.open {
		t.Fatal("资料卡点头像没有打开大图预览")
	}
	if p, ok := a.viewer.current(); !ok || p.URL != raw {
		t.Errorf("预览的头像地址 = %+v，期望 %q", p, raw)
	}
}

// 没有头像地址时画的是按用户名生成的图案，没有原图可看：点头像不该开一扇
// 空预览，也不该留下待打开的图。
func TestAvatarWithoutURLDoesNotOpenViewer(t *testing.T) {
	a := userCardTestApp(t)
	tt := ui.NewTester(a.userCardWindowView, userCardWindowWidth, userCardWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "alice")
	if !ok {
		t.Fatalf("资料卡没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	tt.Frame()

	if a.viewer.open || a.viewer.want != nil {
		t.Fatalf("没有头像地址不该打开预览：open=%v want=%+v", a.viewer.open, a.viewer.want)
	}
}

// 头像还没解出来时先记下点击，加载完成后由资料窗口的下一帧补开预览。
func TestProfileAvatarOpensWhenLoaded(t *testing.T) {
	a := profileWindowApp(t)
	const raw = "https://r2.2libra.com/avatars/jimmy.png"
	a.profile.user.Avatar = raw

	tt := ui.NewTester(a.profileWindowView, profileWindowWidth, profileWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("个人中心没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	if a.viewer.open || a.viewer.want == nil {
		t.Fatalf("未加载时点击应记下待打开：open=%v want=%+v", a.viewer.open, a.viewer.want)
	}

	a.images.put(raw, solidBitmap(128, 128, color.RGBA{B: 200, A: 255}))
	tt.Frame()
	if !a.viewer.open || a.viewer.want != nil {
		t.Fatalf("头像到位后没有补开预览：open=%v want=%+v", a.viewer.open, a.viewer.want)
	}
}

// 头像大图除「另存为」外还能一键下载：工具条上的「下载」直接把原图写进
// 默认目录，文件名带上用户名字；原来的「另存为」仍留在旁边可选路径。
func TestAvatarViewerDownloadsImage(t *testing.T) {
	a := profileWindowApp(t)
	const raw = "https://r2.2libra.com/avatars/jimmy.png"
	a.profile.user.Avatar = raw
	a.images.put(raw, solidBitmap(64, 64, color.RGBA{R: 200, A: 255}))
	png := solidPNG(t, 64, 64, color.RGBA{R: 200, A: 255})
	if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(), png); err != nil {
		t.Fatalf("写头像磁盘缓存失败：%v", err)
	}
	target := filepath.Join(t.TempDir(), "jimmy的头像.png")
	var gotName string
	a.downloadAvatarPathHook = func(name string) (string, error) {
		gotName = name
		return target, nil
	}

	tt := ui.NewTester(a.profileWindowView, profileWindowWidth, profileWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("个人中心没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	vt := newViewerTester(a)
	vt.Frame()
	if !vt.HasText(imageViewerDownload) || vt.HasText(imageViewerSave) {
		t.Fatalf("头像预览应只留一个下载按钮：%q", vt.Texts())
	}
	if !vt.HasText(imageViewerAvatarHint) {
		t.Errorf("头像预览底部仍写着右键另存为：%q", vt.Texts())
	}

	if err := vt.Click(imageViewerDownload); err != nil {
		t.Fatalf("点「下载」失败：%v（%q）", err, vt.Texts())
	}
	waitViewerIdle(t, a)
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, png) {
		t.Fatalf("下载写出的文件不对：%v，%d 字节", err, len(data))
	}
	if gotName != "jimmy" {
		t.Errorf("下载文件名用了 %q，期望 jimmy", gotName)
	}
	_, note := a.viewer.viewerSaveState()
	if !strings.HasPrefix(note, "已下载 ") {
		t.Errorf("下载结果说明 = %q", note)
	}
	vt.Frame()
	if !vt.HasText("已下载 jimmy的头像.png") {
		t.Errorf("预览底部没有报告下载结果：%q", vt.Texts())
	}
}

// 普通配图预览不出现「下载」：一键下载是资料头头像这条路径专用的入口。
func TestArticleViewerHasNoAvatarDownload(t *testing.T) {
	a := viewerDetailApp(t, 0)
	tt := ui.NewTester(a.view, 1100, 760)
	vt := openViewer(t, a, tt, "一")
	if vt.HasText(imageViewerDownload) {
		t.Errorf("配图预览不该出现头像下载入口：%q", vt.Texts())
	}
}

// 下载文件名：用户名加「的头像」，地址决定扩展名；不能进文件名的字符换掉，
// 没有名字时只写「头像」，避免出现「头像的头像.png」。
func TestAvatarDownloadFileName(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{"jimmy", "https://x/a.png", "jimmy的头像.png"},
		{"", "https://x/a.jpeg?v=2", "头像.jpeg"},
		{"头像", "https://x/a.webp", "头像.webp"},
		{"a/b:c", "https://x/a.gif", "a_b_c的头像.gif"},
	}
	for _, c := range cases {
		if got := avatarDownloadFileName(c.name, c.raw); got != c.want {
			t.Errorf("avatarDownloadFileName(%q, %q) = %q，期望 %q", c.name, c.raw, got, c.want)
		}
	}
}

// 头像预览的右键菜单也只给「下载」，不再出现「另存为」；点它一样把原图
// 写进下载目录。
func TestAvatarViewerMenuUsesDownload(t *testing.T) {
	a := profileWindowApp(t)
	const raw = "https://r2.2libra.com/avatars/jimmy.png"
	a.profile.user.Avatar = raw
	a.images.put(raw, solidBitmap(64, 64, color.RGBA{G: 200, A: 255}))
	png := solidPNG(t, 64, 64, color.RGBA{G: 200, A: 255})
	if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(), png); err != nil {
		t.Fatalf("写头像磁盘缓存失败：%v", err)
	}
	target := filepath.Join(t.TempDir(), "jimmy的头像.png")
	a.downloadAvatarPathHook = func(string) (string, error) { return target, nil }

	tt := ui.NewTester(a.profileWindowView, profileWindowWidth, profileWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("个人中心没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	vt := newViewerTester(a)
	vt.Frame()
	vt.Move(550, 380)
	vt.RightClickAt(550, 380)
	vt.Frame()
	if !vt.HasText(imageViewerDownload) || vt.HasText(imageViewerSave) {
		t.Fatalf("头像右键菜单应只给下载：%q", vt.Texts())
	}
	if err := vt.Click(imageViewerDownload); err != nil {
		t.Fatalf("点菜单里的「下载」失败：%v（%q）", err, vt.Texts())
	}
	waitViewerIdle(t, a)
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, png) {
		t.Fatalf("菜单下载写出的文件不对：%v，%d 字节", err, len(data))
	}
}

// Ctrl+S 是第三条保存入口：头像预览里它也走下载，不再弹另存为对话框。
func TestAvatarViewerShortcutDownloads(t *testing.T) {
	a := profileWindowApp(t)
	const raw = "https://r2.2libra.com/avatars/jimmy.png"
	a.profile.user.Avatar = raw
	a.images.put(raw, solidBitmap(64, 64, color.RGBA{B: 200, A: 255}))
	png := solidPNG(t, 64, 64, color.RGBA{B: 200, A: 255})
	if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(), png); err != nil {
		t.Fatalf("写头像磁盘缓存失败：%v", err)
	}
	target := filepath.Join(t.TempDir(), "jimmy的头像.png")
	a.downloadAvatarPathHook = func(string) (string, error) { return target, nil }
	if a.saveImagePathHook != nil {
		t.Fatal("另存为对话框不该被触发")
	}
	a.saveImagePathHook = func(string) (string, error) {
		t.Error("头像预览的 Ctrl+S 走了另存为对话框")
		return "", nil
	}

	tt := ui.NewTester(a.profileWindowView, profileWindowWidth, profileWindowHeight)
	tt.Frame()
	avatar, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("个人中心没有头像：%q", tt.Texts())
	}
	tt.ClickAt(avatar.Bounds.X+avatar.Bounds.W/2, avatar.Bounds.Y+avatar.Bounds.H/2)
	vt := newViewerTester(a)
	vt.Frame()
	vt.Key(ui.Cmd, ui.KeyS)
	waitViewerIdle(t, a)
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, png) {
		t.Fatalf("Ctrl+S 下载写出的文件不对：%v，%d 字节", err, len(data))
	}
}
