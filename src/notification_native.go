package main

import "strings"

// 系统通知的内容：一条消息转成平台通知的标题、正文与操作者头像，以及通知 id
// 与消息 id 之间的编解码。列表与消息中心的展示字段在 notifications.go。

// nativeNotice is what the platform actually shows. Target is where a click
// should land; the app resolves it on the UI thread, never on the platform's
// callback thread.
type nativeNotice struct {
	ID     string
	Title  string
	Body   string
	Target string
	Silent bool // 不播提示音（由通知设置里的「提示音」开关决定）
	// Avatar 是操作者的头像地址，Image 是它转成的 PNG：系统通知用它替换
	// 应用图标，收到谁的消息就显示谁的头像（见 notice_avatar.go）。没有操作者
	// 的消息（系统、升级等）留空，通知退回应用图标。
	Avatar string
	Image  []byte
}

// notificationNative turns a message into the native notification text:
// "@谁 做了什么" as the title, then the target title and the comment body.
// 表态消息没有单一操作者，句首换成合并后的「表情 + 人名」。
func notificationNative(n *notification) nativeNotice {
	v := notificationViewOf(n)
	title := v.Action
	switch {
	case v.ActorName != "":
		title = "@" + v.ActorName + " " + v.Action
	case len(v.Reaction.Groups) > 0:
		if summary := notificationReactionText(v.Reaction); summary != "" {
			title = summary + " " + v.Action
		}
	case v.Kind == "reaction":
		// 没有表情也没有点名：补一个主语，标题不能只剩动词。
		title = "有人" + v.Action
	}
	var lines []string
	if v.TargetTitle != "" {
		lines = append(lines, "《"+v.TargetTitle+"》")
	}
	body := firstNonEmpty(v.Excerpt, v.Detail)
	if body != "" {
		lines = append(lines, body)
	}
	if len(lines) == 0 {
		lines = append(lines, v.TypeLabel)
	}
	notice := nativeNotice{
		ID:     notificationNativeID(n.ID),
		Title:  truncate(title, 80),
		Target: v.TargetURL,
		Avatar: v.ActorAvatar,
	}
	// 表态是聚合事件，没有单一操作者：用第一个表态人的头像，总比整条通知只剩
	// 应用图标更像「有人来找你」。
	if notice.Avatar == "" && len(v.Reaction.People) > 0 {
		notice.Avatar = v.Reaction.People[0].Avatar
	}
	notice.Body = truncate(strings.Join(lines, "\n"), noticeBodyMax)
	return notice
}

// noticeBodyMax 是系统通知正文的长度上限（字符）。
const noticeBodyMax = 220

// noticeIDPrefix 是系统通知 id 的前缀，后面接消息 id。
const noticeIDPrefix = "t2-notification:"

// notificationNativeID 给系统通知一个 id：系统只把这个 id 带回来，点击时据此
// 找回消息与它的跳转目标。
func notificationNativeID(messageID string) string {
	return noticeIDPrefix + messageID
}

// noticeMessageID 是系统通知 id 里那条消息的 id，用于点击后按条标为已读。
// 认不出通知前缀的 id 返回空串：宁可不动已读状态，也不能拿一个猜出来的 id
// 去提交（服务端会把它当成真实消息）。
func noticeMessageID(id string) string {
	if !strings.HasPrefix(id, noticeIDPrefix) {
		return ""
	}
	return strings.TrimPrefix(id, noticeIDPrefix)
}
