package main

import (
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// 统一的用户标识：头像边长必须跟着昵称字号走，字号越大头像越大。
func TestUserTagAvatarFollowsNameSize(t *testing.T) {
	a := testApp(t)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Gap(10).Padding(10).Children(func() {
			a.userTag(c, userTagSpec{Name: "small", Label: "@small", Size: 12, Bold: true})
			a.userTag(c, userTagSpec{Name: "big", Label: "@big", Size: 20, Bold: true})
		})
	}, 400, 240)
	tt.Frame()

	small, ok := tt.AccessByRole(ui.RoleImage, "small")
	if !ok {
		t.Fatalf("12px 昵称旁没有头像：%q", tt.Texts())
	}
	big, ok := tt.AccessByRole(ui.RoleImage, "big")
	if !ok {
		t.Fatalf("20px 昵称旁没有头像：%q", tt.Texts())
	}
	if got, want := small.Bounds.W, userAvatarSize(12); got != want {
		t.Errorf("12px 昵称的头像宽 %.1f，期望 %.1f", got, want)
	}
	if got, want := big.Bounds.W, userAvatarSize(20); got != want {
		t.Errorf("20px 昵称的头像宽 %.1f，期望 %.1f", got, want)
	}
	if big.Bounds.W <= small.Bounds.W {
		t.Errorf("字号变大后头像没有变大：%.1f -> %.1f", small.Bounds.W, big.Bounds.W)
	}
	if !tt.HasText("@small") || !tt.HasText("@big") {
		t.Errorf("昵称文本没有渲染：%q", tt.Texts())
	}
}

// 评论作者与列表行作者的头像跟着昵称字号走：评论区 13px 昵称配 20px 头像。
// 帖子作者的头像也回到同一套规则里——14px 昵称配 21px 头像，放在标题下方
// 随正文滚动，不再在页头单独放大。
func TestDetailAuthorAvatarFollowsNameSize(t *testing.T) {
	a := detailAppWithReplies(t)
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()

	author, ok := tt.AccessByRole(ui.RoleImage, "jimmy")
	if !ok {
		t.Fatalf("帖子作者没有头像：%q", tt.Texts())
	}
	if got, want := author.Bounds.W, userAvatarSize(a.typeSizes().author); got != want {
		t.Errorf("帖子作者头像宽 %.1f，期望 %.1f", got, want)
	}
	// 正文卡片贴着窗口左缘，头像靠卡片自己的 28px 滚动内边距留白，不再贴边。
	if author.Bounds.X < 20 {
		t.Errorf("帖子作者头像应在正文卡片内：x=%.1f", author.Bounds.X)
	}
	for _, name := range []string{"dannyng", "alice", "mod"} {
		comment, ok := tt.AccessByRole(ui.RoleImage, name)
		if !ok {
			t.Fatalf("评论作者 %q 没有头像：%q", name, tt.Texts())
		}
		if got, want := comment.Bounds.W, userAvatarSize(a.typeSizes().meta); got != want {
			t.Errorf("评论作者 %q 的头像宽 %.1f，期望 %.1f", name, got, want)
		}
	}
}

// 通知行的操作者头像画在行首，昵称后面只跟动作，不再重复一张小头像。
func TestNotificationRowShowsActorAvatar(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "mention",
		FromUser: mustObject(t, `{"username":"dannyng"}`),
		Payload:  mustObject(t, `{"commentText":"这条是提及"}`),
	}}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	// 行首头像是一枚独立的图片节点，名字就是操作者昵称；Find 取先出现的
	// 那一处，正好用来核对行首头像的尺寸。
	avatar, ok := tt.Find("dannyng")
	if !ok {
		t.Fatalf("通知操作者没有头像：%q", tt.Texts())
	}
	if got, want := avatar.W, notifAvatarSize; got != want {
		t.Errorf("通知操作者头像宽 %.1f，期望 %.1f", got, want)
	}
	if !tt.HasText("@dannyng") || !tt.HasText("提到了你") {
		t.Errorf("通知文案被改动：%q", tt.Texts())
	}
}

// 普通列表行的副标题把昵称拆出来交给统一组件：作者旁有头像，节点与时间
// 仍在原来的位置。
func TestListSubtitleAuthorGetsAvatar(t *testing.T) {
	a := testApp(t)
	it := itemFrom([]byte(`{"short_id":"A1","title":"测试标题",
		"author":{"username":"bighammer","avatar_url":"https://example.com/a.png"},
		"node":{"name":"职场","slug":"work"},
		"created_at":"2026-11-01T10:00:00.000Z"}`), kindTopic)
	if it.Author != "bighammer" || it.AuthorAvatar != "https://example.com/a.png" {
		t.Fatalf("列表行没有拆出作者与头像：%+v", it)
	}
	if it.SubtitlePrefix != "职场 · " || it.SubtitleSuffix == "" {
		t.Errorf("副标题分段不对：前缀 %q 后缀 %q", it.SubtitlePrefix, it.SubtitleSuffix)
	}
	a.tabs[0].items = []Item{it}
	a.tabs[0].loaded = true
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()

	// 列表行是按钮，头像并入按钮文案；头像标签先于昵称文本出现。
	avatar, ok := tt.Find("bighammer")
	if !ok {
		t.Fatalf("列表行作者没有头像：%q", tt.Texts())
	}
	if got, want := avatar.W, userAvatarSize(11); got != want {
		t.Errorf("列表行作者头像宽 %.1f，期望 %.1f", got, want)
	}
	// 节点名现在是独立的 Lobe Tag，不再连同「 · 」是一段文本。
	if _, ok := tt.Find("职场"); !ok || !tt.HasText("bighammer") {
		t.Errorf("节点标签或作者没有渲染：%q", tt.Texts())
	}
}

// 同一个头像地址只下载一次；缓存命中后再次预取不会再发请求。
func TestPrefetchAvatarsLoadsEachURLOnce(t *testing.T) {
	var hits int32
	pixels := solidPNG(t, 8, 8, marker)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pixels)
	}))
	defer srv.Close()

	a := testApp(t)
	a.autoLoad = true
	a.client = &Client{HTTP: srv.Client()}
	u := srv.URL + "/a.png"
	a.prefetchAvatars(u, u)
	a.prefetchAvatars(u)

	deadline := time.Now().Add(3 * time.Second)
	for a.avatarBitmap(u) == nil {
		if time.Now().After(deadline) {
			t.Fatal("头像没有在 3 秒内加载完成")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 位图就位不等于已经落盘：后台还会把文件写进缓存目录。等它写完再结束，
	// 否则临时目录的清理会和写协程撞上（Windows 上会报「目录不是空的」）。
	waitForDisk(t, a.images, u, imageCacheStable)
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("同一地址请求了 %d 次，期望 1 次", got)
	}
}

// 评论与动态解码出作者头像：评论作者来自 author.avatar_url，被回复人
// 沿用父评论作者的头像；对不上时不借用别人的头像。
func TestCommentRowsCarryAuthorAvatars(t *testing.T) {
	raw := []byte(`{
		"id":"c1","content":"第一楼","floor":1,
		"author":{"username":"dannyng","avatar_url":"https://r2.2libra.com/a.png"},
		"parent":{"id":"p1","content":"父评论","floor":1,
			"author":{"username":"alice","avatar_url":"https://r2.2libra.com/b.png"}},
		"reply_to_username":"alice",
		"post":{"short_id":"P1","title":"帖子"}
	}`)
	it := commentItemFrom(asObject(raw))
	x := it.Extra
	if x == nil {
		t.Fatal("评论行没有富展示字段")
	}
	if x.AuthorAvatar != "https://r2.2libra.com/a.png" {
		t.Errorf("作者头像 = %q", x.AuthorAvatar)
	}
	if x.ReplyToAvatar != "https://r2.2libra.com/b.png" {
		t.Errorf("被回复人头像 = %q", x.ReplyToAvatar)
	}

	mismatched := []byte(`{
		"id":"c2","content":"第二楼","floor":2,
		"author":{"username":"dannyng","avatar_url":"https://r2.2libra.com/a.png"},
		"parent":{"id":"p1","content":"父评论","floor":1,
			"author":{"username":"alice","avatar_url":"https://r2.2libra.com/b.png"}},
		"reply_to_username":"bob"
	}`)
	x2 := commentItemFrom(asObject(mismatched)).Extra
	if x2 == nil || x2.ReplyToAvatar != "" {
		t.Errorf("被回复人与父评论作者不一致时不应借用头像：%+v", x2)
	}
}

// 金币页的排行榜与「收到打赏 @某人」也走同一套用户标识：头像尺寸跟着
// 各自的字号走（排行 13px、流水详情 12px）。
func TestCoinRowsShowUserAvatars(t *testing.T) {
	a := testApp(t)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Gap(8).Padding(8).Children(func() {
			a.coinRankRow(c, coinRankEntry{Rank: 1, Username: "bighammer", Balance: 100})
			a.coinTransactionRow(c, coinTransaction{
				ID: "tx1", Reason: "receive_reward", Amount: 5,
				FromUser: "jimmy", RelateTitle: "一个帖子",
				CreatedAt: "2026-11-01T10:00:00.000Z",
			}, false)
		})
	}, 600, 300)
	tt.Frame()

	rank, ok := tt.Find("bighammer")
	if !ok {
		t.Fatalf("排行榜用户名旁没有头像：%q", tt.Texts())
	}
	if got, want := rank.W, userAvatarSize(13); got != want {
		t.Errorf("排行榜头像宽 %.1f，期望 %.1f", got, want)
	}
	from, ok := tt.Find("jimmy")
	if !ok {
		t.Fatalf("打赏详情里没有头像：%q", tt.Texts())
	}
	if got, want := from.W, userAvatarSize(12); got != want {
		t.Errorf("打赏人像宽 %.1f，期望 %.1f", got, want)
	}
	if !tt.HasText("@jimmy") || !tt.HasText("收到打赏") {
		t.Errorf("打赏文案没有保留：%q", tt.Texts())
	}
}

// 金币排行榜每条记录只占一行，金额固定在最右侧，并用金币金加粗显示。
func TestCoinRankRowSingleLineGoldCoin(t *testing.T) {
	a := testApp(t)
	tt := ui.NewTester(func(c *ui.Context) {
		a.coinRankRow(c, coinRankEntry{Rank: 1, Username: "bighammer", Balance: 1139778})
	}, 480, 80)
	tt.Frame()

	name, ok := tt.Find("bighammer")
	if !ok {
		t.Fatalf("排行榜缺少昵称：%q", tt.Texts())
	}
	coin, ok := tt.Find("1,139,778 金币")
	if !ok {
		t.Fatalf("排行榜缺少金币金额：%q", tt.Texts())
	}
	if coin.X <= name.X+name.W {
		t.Errorf("金币没有固定在最右侧：昵称 x=%.0f w=%.0f，金币 x=%.0f", name.X, name.W, coin.X)
	}
	if dy := (coin.Y + coin.H/2) - (name.Y + name.H/2); dy < -10 || dy > 10 {
		t.Errorf("金币与昵称不在同一行：昵称 y=%.0f h=%.0f，金币 y=%.0f h=%.0f",
			name.Y, name.H, coin.Y, coin.H)
	}
	if got := countGoldPixels(tt.Image(), coin); got < 20 {
		t.Errorf("金币金额没有用金币颜色：金色像素 %d 个", got)
	}
}

// countGoldPixels 数矩形里偏金的像素：红 > 绿 > 蓝且红蓝差明显，
// 用来排除白底与灰阶文字。
func countGoldPixels(img *image.RGBA, r ui.Rect) int {
	if img == nil {
		return 0
	}
	x0, y0 := max(int(r.X), img.Bounds().Min.X), max(int(r.Y), img.Bounds().Min.Y)
	x1, y1 := min(int(r.X+r.W), img.Bounds().Max.X), min(int(r.Y+r.H), img.Bounds().Max.Y)
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			rr, gg, bb, _ := img.At(x, y).RGBA()
			r8, g8, b8 := byte(rr>>8), byte(gg>>8), byte(bb>>8)
			if r8 > g8 && g8 > b8 && r8-b8 > 30 {
				n++
			}
		}
	}
	return n
}

// 通知里的表态行首也展示表态人的头像：聚合事件没有唯一操作者，取点名里的
// 第一位；表情胶囊与名单文案照旧，名单里不重复画头像。
func TestNotificationReactionRowHasAvatar(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n2","type":"reaction",
		"payload":{"relations":[{"emoji":"👍","username":"alice"},{"emoji":"👍","username":"bob"}],
			"reactions":{"👍":3}}
	}`))
	if n == nil {
		t.Fatal("消息解码失败")
	}
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.items = []Item{{Key: "n2", Notif: n}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	// 行首画第一位表态人的头像，尺寸与其他通知一致；其他点名仍是纯文本，
	// 免得一行里连续出现几个小头像把「几个表情、都有谁」这句短话挤散。
	avatar, ok := tt.Find("alice")
	if !ok {
		t.Fatalf("表态行首没有表态人头像：%q", tt.Texts())
	}
	if got, want := avatar.W, notifAvatarSize; got != want {
		t.Errorf("表态头像宽 %.1f，期望 %.1f", got, want)
	}
	if _, ok := tt.Find("bob"); ok {
		t.Errorf("名单里的 bob 不该重复画头像：%q", tt.Texts())
	}
	if !tt.HasText("👍 3") || !tt.HasText("@alice") || !tt.HasText("@bob") {
		t.Errorf("表态文案没有保留：%q", tt.Texts())
	}
}

// 头像图片必须按头像框的实际尺寸绘制。ui.Avatar 的图片子元素按主题字号的
// 2.25 倍创建，外部缩小头像框后图片仍按大尺寸绘制，被圆圈裁成中间一块；
// 这里用一张四周带绿色边框的图片验证边框能画到头像边缘，说明整图完整显示。
func TestAvatarImageIsNotCropped(t *testing.T) {
	const src = 40
	img := image.NewRGBA(image.Rect(0, 0, src, src))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := 0; y < src; y++ {
		for x := 0; x < src; x++ {
			c := white
			if x < 2 || y < 2 || x >= src-2 || y >= src-2 {
				c = marker
			}
			img.SetRGBA(x, y, c)
		}
	}
	bmp := ui.NewBitmap(img)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Padding(10).Children(func() {
			avatarView(c, "borderuser", bmp, 18)
		})
	}, 80, 80)
	tt.Frame()

	r, ok := tt.Find("borderuser")
	if !ok {
		t.Fatalf("头像没有渲染：%q", tt.Texts())
	}
	if r.W != 18 || r.H != 18 {
		t.Errorf("头像框 = %.0f×%.0f，期望 18×18", r.W, r.H)
	}
	if n := countMarker(tt.Image()); n == 0 {
		t.Error("头像图片的绿色边框没有画出来：图片没有按头像框尺寸完整显示")
	}
}

// 没有图片时画按昵称生成的图案：不再出现昵称首字母，图案有底色与图形两
// 种颜色，同一个昵称每次画出来完全一致，不同昵称画出来的不一样。
func TestAvatarIdenticonFallback(t *testing.T) {
	render := func(name string) (*ui.Tester, *image.RGBA) {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Padding(10).Children(func() {
				avatarView(c, name, nil, 32)
			})
		}, 80, 80)
		tt.Frame()
		return tt, tt.Image()
	}

	tt, img := render("jimmy")
	if _, ok := tt.Find("J"); ok {
		t.Errorf("头像仍在画昵称首字母：%q", tt.Texts())
	}
	avatar, ok := tt.Find("jimmy")
	if !ok {
		t.Fatalf("头像没有渲染：%q", tt.Texts())
	}
	if n := avatarColorCount(img, avatar); n < 2 {
		t.Errorf("头像只有 %d 种颜色，没有画出图案", n)
	}

	_, again := render("jimmy")
	if !samePixels(img, again) {
		t.Error("同一个昵称两次画出的图案不一致")
	}
	_, other := render("alice")
	if samePixels(img, other) {
		t.Error("不同昵称画出了同一张图案")
	}
}

// avatarColorCount 数头像框里的颜色种类，用来判断有没有画出图案。
func avatarColorCount(img *image.RGBA, box ui.Rect) int {
	seen := map[uint32]bool{}
	for y := int(box.Y); y < int(box.Y+box.H); y++ {
		for x := int(box.X); x < int(box.X+box.W); x++ {
			r, g, b, a := img.At(x, y).RGBA()
			seen[uint32(r>>8)<<24|uint32(g>>8)<<16|uint32(b>>8)<<8|uint32(a>>8)] = true
		}
	}
	return len(seen)
}

// samePixels 比较两帧的像素是否完全一致。
func samePixels(a, b *image.RGBA) bool {
	if a.Bounds() != b.Bounds() {
		return false
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			return false
		}
	}
	return true
}

// 头像地址是不透明完整地址或 null：不解析路径、不推断归属、不拼域名。
func TestAvatarAddressOpaque(t *testing.T) {
	cases := map[string]string{
		"":                               "",
		"  https://r2.2libra.com/a.png ": "https://r2.2libra.com/a.png",
		"//r2.2libra.com/a.png":          "//r2.2libra.com/a.png",
		"/avatars/a.png":                 "/avatars/a.png",
		"https://cdn.example/a.png":      "https://cdn.example/a.png",
		// 新的随机标识与历史形态（带时间戳后缀）都原样保留。
		"https://r2.2libra.com/avatars/q7/8f3Kx2mQ7pR1tV5z.webp": "https://r2.2libra.com/avatars/q7/8f3Kx2mQ7pR1tV5z.webp",
		"https://r2.2libra.com/avatars/12345_1699999999.png":     "https://r2.2libra.com/avatars/12345_1699999999.png",
		"https://cdn.example.com/a/b.webp?v=2":                   "https://cdn.example.com/a/b.webp?v=2",
	}
	for in, want := range cases {
		if got := avatarAddress(in); got != want {
			t.Errorf("avatarAddress(%q) = %q，期望 %q", in, got, want)
		}
	}
}
