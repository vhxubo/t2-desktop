package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

const feedPicURL = "https://r2.2libra.com/i/2026/12/1RolWZvWKJGZ27Ll.png"

// 动态页需要登录态，否则主视图会停在授权引导页。
func signedInFeedApp(t *testing.T) *app {
	t.Helper()
	a := testApp(t)
	if err := a.auth.storeToken(tokenData{AccessToken: "test", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	return a
}

// 动态里的帖子正文和详情页正文共用 Markdown 渲染：图片语法要画成图片，
// 不能留下 ![image](...) 原文，也不该在标题里再重复一遍这段标记。
func TestTimelinePostBodyRendersMarkdownImage(t *testing.T) {
	a := signedInFeedApp(t)
	a.images.put(feedPicURL, solidBitmap(64, 64, marker))
	const content = "![image](" + feedPicURL + ")"
	it := itemFrom([]byte(`{"short_id":"S1","title":"帖子标题","content":"`+content+`","author":{"username":"alice"}}`), kindTopic)
	if it.Extra == nil || it.Extra.Content != content {
		t.Fatalf("归一结果没留下原始正文：%+v", it.Extra)
	}
	a.tab = 6
	a.tabs[6].loaded = true
	a.tabs[6].items = []Item{it}
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()
	if !tt.HasText("帖子标题") {
		t.Errorf("标题丢了：%q", tt.Texts())
	}
	if tt.HasText("![image]") {
		t.Errorf("Markdown 图片语法没被渲染掉：%q", tt.Texts())
	}
	if n := countMarker(tt.Image()); n == 0 {
		t.Error("动态正文里的配图没有画出来")
	}
}

// 短动态没有标题时接口把正文摊在 content 里，列表行会拿它当标题。正文
// 已经由 Markdown 视图画出，标题里不能再出现一遍带标记的原文。
func TestTimelineMomentDoesNotShowRawMarkdownTitle(t *testing.T) {
	a := signedInFeedApp(t)
	a.images.put(feedPicURL, solidBitmap(64, 64, marker))
	const content = "![image](" + feedPicURL + ")"
	it := itemFrom([]byte(`{"short_id":"S2","content":"`+content+`","author":{"username":"alice"}}`), kindTopic)
	a.tab = 6
	a.tabs[6].loaded = true
	a.tabs[6].items = []Item{it}
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()
	if tt.HasText("![image]") {
		t.Errorf("无标题动态仍把原始标记显示在标题里：%q", tt.Texts())
	}
	if n := countMarker(tt.Image()); n == 0 {
		t.Error("无标题动态里的配图没有画出来")
	}
}

// 动态流里摊平在顶层的 content 会被认成评论行，图片语法同样该按图渲染。
func TestTimelineFlatContentRendersMarkdownImage(t *testing.T) {
	a := signedInFeedApp(t)
	a.images.put(feedPicURL, solidBitmap(64, 64, marker))
	const content = "![image](" + feedPicURL + ")"
	it := itemFrom([]byte(`{"short_id":"S4","content":"`+content+`","author":{"username":"alice"}}`), kindTimeline)
	a.tab = 6
	a.tabs[6].loaded = true
	a.tabs[6].items = []Item{it}
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()
	if tt.HasText("![image]") {
		t.Errorf("正文里的图片语法没被渲染掉：%q", tt.Texts())
	}
	if n := countMarker(tt.Image()); n == 0 {
		t.Error("正文里的配图没有画出来")
	}
}

// 动态流里的评论行也走详情页同款 Markdown，图片语法同样按图渲染。
func TestTimelineCommentBodyRendersMarkdownImage(t *testing.T) {
	a := signedInFeedApp(t)
	a.images.put(feedPicURL, solidBitmap(64, 64, marker))
	const content = "![image](" + feedPicURL + ")"
	it := itemFrom([]byte(`{"comment":{"id":"c1","content":"`+content+`"},"author":{"username":"alice"},"post":{"short_id":"S3"}}`), kindTimeline)
	if it.Extra == nil || it.Extra.Content != content {
		t.Fatalf("归一结果没留下原始正文：%+v", it.Extra)
	}
	a.tab = 6
	a.tabs[6].loaded = true
	a.tabs[6].items = []Item{it}
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()
	if tt.HasText("![image]") {
		t.Errorf("评论正文里的图片语法没被渲染掉：%q", tt.Texts())
	}
	if n := countMarker(tt.Image()); n == 0 {
		t.Error("动态里评论正文的配图没有画出来")
	}
}
