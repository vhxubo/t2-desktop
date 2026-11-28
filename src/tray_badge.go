package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"runtime"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// 托盘角标：把未读条数画到托盘图标上（macOS 用菜单栏标题，见 syncTrayBadge）。
// 图标是 32×32 的 PNG，角标压在右下角：红底白字、白描边，深浅两套都从对应的
// 原图合成。未读为 0、没登录或用户关了角标偏好时直接复用原图。

var (
	trayBadgeFaceOnce sync.Once
	trayBadgeFaceVal  font.Face
	trayBadgeFaceErr  error
)

// trayBadgeFace 是画角标数字用的小字号字体。goregular 随 x/image 一起链接，
// 不用另外放字体文件；Face 不是并发安全的，只在主线程（及无头测试）用。
func trayBadgeFace() (font.Face, error) {
	trayBadgeFaceOnce.Do(func() {
		f, err := opentype.Parse(goregular.TTF)
		if err != nil {
			trayBadgeFaceErr = err
			return
		}
		trayBadgeFaceVal, trayBadgeFaceErr = opentype.NewFace(f, &opentype.FaceOptions{
			Size: 10, DPI: 72, Hinting: font.HintingFull,
		})
	})
	return trayBadgeFaceVal, trayBadgeFaceErr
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

	face, err := trayBadgeFace()
	if err != nil {
		return nil, err
	}
	measure := font.Drawer{Face: face}
	textW := measure.MeasureString(text).Round()
	pad := 4
	w := textW + pad*2
	h := 14
	if maxW := bounds.Dx() - 1; w > maxW {
		w = maxW
	}
	x0 := bounds.Dx() - w - 1
	y0 := bounds.Dy() - h - 1
	rect := image.Rect(x0, y0, x0+w, y0+h)

	// 白描边压住任务栏的任何底色，中间再填红色。
	fillRoundRect(rgba, rect, h/2, color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
	fillRoundRect(rgba, image.Rect(rect.Min.X+1, rect.Min.Y+1, rect.Max.X-1, rect.Max.Y-1), h/2-1,
		color.RGBA{R: 0xE5, G: 0x48, B: 0x4D, A: 0xFF})

	metrics := face.Metrics()
	ascent, descent := metrics.Ascent.Round(), metrics.Descent.Round()
	baseline := y0 + (h-(ascent+descent))/2 + ascent
	d := font.Drawer{
		Dst:  rgba,
		Src:  image.NewUniform(color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}),
		Face: face,
		Dot:  fixed.P(x0+(w-textW)/2, baseline),
	}
	d.DrawString(text)

	var out bytes.Buffer
	if err := png.Encode(&out, rgba); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// fillRoundRect 用逐像素判定画圆角矩形：托盘只有 32×32，没必要引入矢量库。
func fillRoundRect(dst *image.RGBA, r image.Rectangle, radius int, c color.Color) {
	if r.Empty() || radius <= 0 {
		return
	}
	if radius*2 > r.Dx() {
		radius = r.Dx() / 2
	}
	if radius*2 > r.Dy() {
		radius = r.Dy() / 2
	}
	insideX := r.Min.X + radius
	endX := r.Max.X - radius
	insideY := r.Min.Y + radius
	endY := r.Max.Y - radius
	rr := radius * radius
	for y := r.Min.Y; y < r.Max.Y; y++ {
		cy := y
		if cy < insideY {
			cy = insideY
		} else if cy >= endY {
			cy = endY - 1
		}
		for x := r.Min.X; x < r.Max.X; x++ {
			cx := x
			if cx < insideX {
				cx = insideX
			} else if cx >= endX {
				cx = endX - 1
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
