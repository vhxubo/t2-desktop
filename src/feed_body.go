package main

import "github.com/egoist/mygo/ui"

// 动态行的正文和详情页正文走同一套 Markdown 渲染：配图、表情、链接与列表
// 都由 newMarkdownOptions 的 Block 接管（见 detail_ui.go / article_render.go）。
// 这里只换列表场景的排版：字号跟着动态摘要走，配图限高，视图不占可选取层，
// 点正文仍落到整行。没有正文的行继续用原来的纯文本摘要。
const feedImageMaxH float32 = 240

var feedTextStyle = mdTextStyle{
	size: richPreviewFontSize, line: 1.55, block: 0.5, item: 0.25,
	imageMaxH: feedImageMaxH,
}

// feedBodyView 渲染动态 / 帖子行的原始 Markdown。表情短码先换成站内图片
// 语法，和详情页正文、评论正文同一条路；读过的帖子整块压灰，没读的保持
// Markdown 主题正文色。
func (a *app) feedBodyView(c *ui.Context, src string, read bool) ui.Element {
	o := a.feedMd
	if o == nil {
		o = newMarkdownOptions(a, feedTextStyle, false, true)
	}
	body := a.markdownView(c, replaceEmoji(src, a.emojis, true), o)
	if read {
		return body.Opacity(readCommentBodyOpacity)
	}
	return body
}
