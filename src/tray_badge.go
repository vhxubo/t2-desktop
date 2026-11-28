package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// 托盘角标：把未读条数画到托盘图标上（macOS 用菜单栏标题，见 syncTrayBadge）。
// 图标是 32×32 的 PNG，但 Windows 通知区域把它缩到 16×16（高分屏才是 32）。
// 角标是右下角的正圆，直径刚好包住数字（不盖住左上角主体）；数字用粗体，
// 一位 14px、两位 12px、99+ 10px，缩到 16px 后仍能看出是数字。未读为 0、
// 没登录或用户关了角标偏好时复用原图。

var (
	trayBadgeFontOnce sync.Once
	trayBadgeFont     *opentype.Font
	trayBadgeFontErr  error
	trayBadgeFacesMu  sync.Mutex
	trayBadgeFaces    = map[int]font.Face{}
)

// trayBadgeFace 按字号缓存粗体 Face。gobold 随 x/image 一起链接，不用另放字体
// 文件；Face 不是并发安全的，只在主线程（及无头测试）用。
func trayBadgeFace(size int) (font.Face, error) {
	trayBadgeFontOnce.Do(func() {
		trayBadgeFont, trayBadgeFontErr = opentype.Parse(gobold.TTF)
	})
	if trayBadgeFontErr != nil {
		return nil, trayBadgeFontErr
	}
	trayBadgeFacesMu.Lock()
	defer trayBadgeFacesMu.Unlock()
	if face, ok := trayBadgeFaces[size]; ok {
		return face, nil
	}
	face, err := opentype.NewFace(trayBadgeFont, &opentype.FaceOptions{
		Size: float64(size), DPI: 72, Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, err
	}
	trayBadgeFaces[size] = face
	return face, nil
}

// trayBadgeText 是托盘图标角标显示的数值：与标题栏铃铛同源，受「显示未读角标」
// 总开关与「托盘图标显示未读数」单独开关双重控制；没登录或 0 条时返回空串。
func (a *app) trayBadgeText() string {
	if a == nil || a.auth == nil || !a.auth.loggedIn() {
		return ""
	}
	p := a.notifPrefs()
	if !p.badgeEnabled() || !p.trayBadgeEnabled() {
		return ""
	}
	return unreadCountText(a.unread)
}

// trayMenuBadgeText 是托盘菜单里通知项的角标：只受总开关管，「托盘图标显示
// 未读数」关掉时菜单里仍能看到未读数。
func (a *app) trayMenuBadgeText() string {
	if a == nil || a.auth == nil || !a.auth.loggedIn() || !a.notifPrefs().badgeEnabled() {
		return ""
	}
	return unreadCountText(a.unread)
}

// trayBadgeState 记下托盘上已经画出的角标。只有文本或深浅变了才去碰原生
// 图标：publish 每帧都可能跑，不能每次重新编码 PNG。只在主线程读写。
type trayBadgeState struct {
	text string
	dark bool
	set  bool
}

func (s *trayBadgeState) needsUpdate(text string, dark bool) bool {
	return !s.set || s.text != text || s.dark != dark
}

func (s *trayBadgeState) applied(text string, dark bool) {
	s.text, s.dark, s.set = text, dark, true
}

func (s *trayBadgeState) reset() { *s = trayBadgeState{} }

// trayBadgeUsesTitle 报告托盘角标是否走菜单栏标题。macOS 的菜单项可以在图标
// 旁显示文字，且不会像合成小图那样糊；Windows 的 SetTitle 是空实现，Linux 的
// 标签行为随面板而异，这两处都画图标。
func trayBadgeUsesTitle() bool { return runtime.GOOS == "darwin" }

// syncTrayBadge 按当前账号状态与外观刷新托盘角标。必须在主线程调用：
// publish / applyIcons / startTray / 偏好变更都在主线程。托盘创建失败时
// d.tray 为 nil，整段是空操作。
func (d *desktop) syncTrayBadge(dark bool) {
	if d.tray == nil && d.trayBadgeApply == nil {
		return
	}
	text := ""
	if d.app != nil {
		text = d.app.trayBadgeText()
	}
	if !d.trayBadge.needsUpdate(text, dark) {
		return
	}
	// 无头测试把原生操作换成记录调用，不碰 mygo 的托盘资源。
	if d.trayBadgeApply != nil {
		d.trayBadgeApply(text, dark)
		d.trayBadge.applied(text, dark)
		return
	}
	if text == "" || trayBadgeUsesTitle() {
		// macOS 的标题、以及清掉角标时，都回到原图。
		if err := d.tray.SetIcon(trayIcons.forDark(dark), false); err != nil {
			log.Printf("切换托盘图标失败：%v", err)
		}
		if trayBadgeUsesTitle() {
			d.tray.SetTitle(text)
		}
		d.trayBadge.applied(text, dark)
		return
	}
	icon, err := trayBadgePNG(dark, text)
	if err != nil {
		log.Printf("生成托盘角标失败：%v", err)
		return
	}
	if err := d.tray.SetIcon(icon, false); err != nil {
		log.Printf("切换托盘角标失败：%v", err)
		return
	}
	d.trayBadge.applied(text, dark)
}

// trayBadgeFontSize 按位数挑字号：一位最醒目，两位收一档，99+ 再收一档给
// 加号留位置。最小 10px，再小缩到 16px 托盘就认不出数字。
func trayBadgeFontSize(digits, suffix string) int {
	if suffix != "" {
		return 10
	}
	if len([]rune(digits)) >= 2 {
		return 12
	}
	return 14
}

// trayBadgePNG 在深浅托盘原图上合成未读角标。空文本直接返回原图，调用方据此
// 把图标复原。渲染失败返回错误，由 syncTrayBadge 记日志并保留上一张图标。
func trayBadgePNG(dark bool, text string) ([]byte, error) {
	base := trayIcons.forDark(dark)
	if text == "" {
		return base, nil
	}
	src, err := png.Decode(bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)

	// 「99+」三个字符塞进 16px 象限会糊成一团，拆成两位数字 + 手绘小加号。
	digits, suffix := text, ""
	if strings.HasSuffix(digits, "+") {
		digits, suffix = strings.TrimSuffix(digits, "+"), "+"
	}
	face, err := trayBadgeFace(trayBadgeFontSize(digits, suffix))
	if err != nil {
		return nil, err
	}

	white := color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	red := color.RGBA{R: 0xE5, G: 0x48, B: 0x4D, A: 0xFF}
	// 正圆角标，直径刚好包住数字（32×32 里 22px，比之前的 24px 收一档），
	// 贴右下角；白描边 + 红底 + 数字都在图标内，左上角留给主体图标。
	radius := bounds.Dx() * 11 / 32
	cx, cy := bounds.Max.X-1-radius, bounds.Max.Y-1-radius
	fillCircle(rgba, cx, cy, radius, white)
	fillCircle(rgba, cx, cy, radius-1, red)

	// 按字形实际墨迹居中，避免字体上下留白把数字挤到角标边缘。
	whiteSrc := image.NewUniform(white)
	drawCentered := func(f font.Face, s string, x, y int) {
		ink, _ := (&font.Drawer{Face: f}).BoundString(s)
		d := font.Drawer{
			Dst:  rgba,
			Src:  whiteSrc,
			Face: f,
			Dot: fixed.Point26_6{
				X: fixed.I(x) - (ink.Min.X+ink.Max.X)/2,
				Y: fixed.I(y) - (ink.Min.Y+ink.Max.Y)/2,
			},
		}
		d.DrawString(s)
	}
	// 红底收得刚好，99+ 三字一起居中即可；早期小象限里「+」会被抗锯齿吃掉，
	// 才拆出手绘加号，现在 10px 粗体直接画更清楚。
	drawCentered(face, digits+suffix, cx, cy)

	var out bytes.Buffer
	if err := png.Encode(&out, rgba); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// fillCircle 用逐像素判定画实心圆：托盘只有 32×32，没必要引入矢量库。
// 边界由调用方保证落在 dst 内。
func fillCircle(dst *image.RGBA, cx, cy, radius int, c color.Color) {
	bounds := dst.Bounds()
	rr := radius * radius
	for y := cy - radius; y <= cy+radius; y++ {
		if y < bounds.Min.Y || y >= bounds.Max.Y {
			continue
		}
		for x := cx - radius; x <= cx+radius; x++ {
			if x < bounds.Min.X || x >= bounds.Max.X {
				continue
			}
			dx, dy := x-cx, y-cy
			if dx*dx+dy*dy <= rr {
				dst.Set(x, y, c)
			}
		}
	}
}

// syncTrayBadgeFromApp 供 app 在各处调用：把主线程上的状态变化接到托盘。
func (a *app) syncTrayBadgeFromApp() {
	if a == nil || a.desktop == nil {
		return
	}
	a.desktop.syncTrayBadge(currentIconDark())
}

// applyTrayBadge 是 mygo.Tray 的一层薄封装，让 applyIcons 的外观切换也走同一
// 份去重状态（见 app_icon.go）。
func (d *desktop) applyTrayBadge(dark bool) {
	d.syncTrayBadge(dark)
}
