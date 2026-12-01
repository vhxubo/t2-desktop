package main

import (
	"bytes"
	"image"
	"image/png"
	"log"
	"time"
)

// 系统通知的头像：默认显示的是应用图标（Windows 上是托盘图标，还带着未读
// 角标），收到谁的消息就应该看到谁的头像。mygo 的 NotificationOptions.Image
// 在 Windows 上就是气泡的大图标、macOS 上是附件缩略图、Linux 上是通知图片，
// 把操作者头像转成一张小 PNG 交给它即可。

// noticeAvatarSide 是通知头像的像素边长上限。Windows 的气泡大图标按图标尺寸
// 画（2 倍 SM_CXICON），Windows 11 的 toast 再缩到 40 DIP；128 已经足够清晰，
// 也远小于系统通知的体积限制。
const noticeAvatarSide = 128

// noticeAvatarTimeout 是通知头像下载的超时。通知要及时出现：头像没在这个
// 时间里拿到就先发出去（退回应用图标），不让一条消息等一次慢请求。
const noticeAvatarTimeout = 3 * time.Second

// attachNoticeImages 给每条通知补上操作者头像。它可能要走一次网络，只能在
// 后台协程里调用（见 showNotices）。
func (a *app) attachNoticeImages(notices []nativeNotice) {
	for i := range notices {
		if notices[i].Avatar == "" {
			continue
		}
		notices[i].Image = a.noticeAvatarImage(notices[i].Avatar)
	}
}

// noticeAvatarImage 取一条通知要显示的头像，编码成系统通知能用的 PNG。
// 先读图片缓存的磁盘副本（这张头像在界面上出现过就直接命中），没有再按配置的
// 代理下载一次并落盘；任何一步失败都返回 nil，通知退回应用图标。
func (a *app) noticeAvatarImage(raw string) []byte {
	raw = avatarAddress(raw)
	if a == nil || a.images == nil || raw == "" {
		return nil
	}
	if _, err := parseImageURL(raw); err != nil {
		return nil
	}
	data, cached := a.images.readDisk(raw, imageCacheStable)
	if !cached {
		if !a.autoLoad {
			return nil // headless 测试不碰网络
		}
		var err error
		if data, err = fetchImageBytesWithin(a.client.httpClient(), raw, noticeAvatarTimeout); err != nil {
			log.Printf("通知头像下载失败：%v", err)
			return nil
		}
		if err := a.images.writeDisk(raw, imageCacheStable, a.images.generation(), data); err != nil {
			log.Printf("通知头像缓存写入失败：%v", err)
		}
	}
	out, err := noticeAvatarPNG(data)
	if err != nil {
		log.Printf("通知头像编码失败：%v", err)
		return nil
	}
	return out
}

// noticeAvatarPNG 把头像原图重编码成系统通知能解码的 PNG：站内头像可能是
// WebP，Windows 的图标解码器认不出来；顺带缩到通知需要的尺寸，不把原图整张
// 塞进通知。
func noticeAvatarPNG(data []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		// 动画 WebP 不在 x/image/webp 的支持范围里，退回首帧（与图片缓存同一
		// 套处理）。
		if frame := webpFirstFrame(data); frame != nil {
			if still, _, ferr := image.Decode(bytes.NewReader(frame)); ferr == nil {
				img, err = still, nil
			}
		}
	}
	if err != nil || img == nil {
		return nil, err
	}
	img = scaleToMaxSide(img, noticeAvatarSide)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
