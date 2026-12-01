package main

import (
	"context"
	"log"
	"strings"

	"github.com/egoist/mygo/ui"
)

// loginView 只是回退页：正常登录在标题栏点一下就打开浏览器、等系统跳回，
// 不需要来这里。它只在授权失败、或用户主动选择粘贴回调链接时出现。
func (a *app) loginView(c *ui.Context) {
	t := c.Theme()
	a.titleBar(c)
	ui.Divider(c)
	ui.Column(c).Fill().Padding(20, 24).Gap(12).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			// 返回是图标按钮：这一行左边只放一个左箭头，标题就能贴住左边，
			// 点了会放弃还没完成的授权，这件事写在 Tooltip 里。
			if iconActionButton(c, chevronLeftIcon, "返回",
				"回到列表；离开这一页会放弃还没完成的授权").Clicked() {
				// 从授权弹窗的「粘贴回调」来到这一页时，离开就等于放弃这次
				// 授权：清掉授权状态，避免以后再弹过期提示。
				if a.hasPendingAuthorization() {
					a.cancelAuthGate("已取消授权")
				}
				a.pageName = "list"
			}
			ui.Text(c, "登录 2Libra").FontSize(18).Bold()
			ui.Spacer(c).Grow(1)
			if name := a.auth.username(); name != "" {
				pro, _ := a.auth.proStatus()
				a.userTag(c, userTagSpec{
					Name:   name,
					Avatar: a.auth.avatarURL(),
					Label:  "当前：" + name,
					Size:   12,
					Color:  t.TextMuted,
					Pro:    pro,
				})
				if ui.Button(c, "退出登录").Clicked() {
					a.logoutAccount()
				}
			}
		})
		ui.Divider(c)
		if warn := a.schemeWarning(); warn != "" {
			ui.Text(c, warn).FontSize(12).TextColor(t.Danger).MaxLines(4)
		}
		if a.loginMsg != "" {
			ui.Text(c, a.loginMsg).TextColor(t.TextMuted).MaxLines(4)
		}
		if a.hasPendingAuthorization() {
			ui.Text(c, "完成这次授权后，请回到刚才的页面自己再点一次操作。").FontSize(12).TextColor(t.TextMuted)
		}
		if ui.PrimaryButton(c, "打开浏览器授权").Clicked() {
			a.startLoginFromPage()
		}
		if ui.Button(c, "注册账号").Clicked() {
			a.openSignup()
		}
		ui.Text(c, "浏览器没有自动跳回？把地址栏里的完整链接粘贴到这里，完成同一次授权：").
			FontSize(12).TextColor(t.TextMuted)
		ui.TextInput(c, &a.callbackURL).Label("回调链接").Placeholder(defaultRedirectURI + "?code=...&state=...").FillWidth()
		if ui.Button(c, "用回调链接完成登录").Clicked() {
			if err := a.completeLoginCallback(a.callbackURL); err != nil {
				a.loginMsg = err.Error()
			} else {
				a.loginMsg = "已收到回调，正在用授权码换取令牌…"
			}
		}
		ui.Divider(c)
		ui.Text(c, "本应用由第三方开发者独立开发运营，与 2Libra 无隶属或合作关系。2Libra 仅提供账号授权与接口，不对本应用的可用性、内容与数据处理负责。你可以随时在 2Libra 的「授权应用」页面撤销本应用的授权。应用内展示的内容版权归原作者所有，详情页保留作者昵称与原文链接。").
			FontSize(11).TextColor(t.TextMuted).MaxLines(4)
		ui.Spacer(c).Grow(1)
	})
}

// completeLoginCallback 是登录回退页上「用回调链接完成登录」：浏览器没自动
// 跳回时，用户粘贴的地址同样交给唯一的会话完成授权。
func (a *app) completeLoginCallback(raw string) error {
	return a.auth.Complete(raw)
}

// handleCallbackURL receives the OS deep link. The PKCE verifier is held in
// memory, so a callback that cold-started the app cannot resume the login.
//
// The link is echoed to the console on every delivery: mygo dev forwards the
// app's stdout/stderr, and a callback the system never delivered and one it
// delivered in an unexpected spelling both look like "nothing happened" in
// the window. Only the console tells them apart.
func (a *app) handleCallbackURL(raw string) {
	raw = strings.TrimSpace(raw)
	if !hasCallbackScheme(raw) {
		log.Printf("深链：忽略非本应用协议的链接 %q", raw)
		return
	}
	log.Printf("深链：收到 %q", raw)
	if !isCallbackLink(raw) {
		// It is our scheme but not the callback path. Links carrying a code
		// are attempts at logging in: dropping them silently leaves the user
		// on the login page with no idea what happened, so say what arrived.
		if strings.Contains(raw, "code=") {
			a.loginMsg = "收到的系统回调地址与 " + defaultRedirectURI + " 不一致：" + raw + "。请把浏览器地址栏里的完整链接粘贴到下方完成登录。"
			a.status = a.loginMsg
			a.pageName = "login"
			return
		}
		return // some other deep link of this app, not an OAuth callback
	}
	if err := a.auth.Complete(raw); err != nil {
		a.loginMsg = "回调无法完成登录：" + err.Error() + "。如果应用是被浏览器链接刚启动的，PKCE 会话不在本进程，请点「打开浏览器授权」重新发起。"
		a.status = a.loginMsg
		a.pageName = "login"
		return
	}
	a.loginMsg = "已收到系统回调，正在用授权码换取令牌…"
}

// raiseMainWindow 把主窗口放到最前面。系统投来深链（OAuth 回调）时，窗口可能
// 处于最小化、收进托盘（Hide）或只是被别的窗口盖住三种状态：用户刚在浏览器里
// 点了这个链接，期望本窗口立即出现，所以统一拉起。Windows/Linux 上深链是浏览器
// 拉起的新进程转发过来的，那个新进程退出前已经把前台权限让给本进程
// （AllowForeground），因此这次抢前台是被系统允许的。各附属窗口的「打开即拉起」
// 用的也是这套 IsMinimized→Restore / Show / Focus / Invalidate 写法。
func (a *app) raiseMainWindow() {
	// 老板键藏起窗口后，用户从托盘或深链把界面叫回来：同步清掉隐藏状态，
	// 下一次老板键才会重新隐藏，而不是先做一次无意义的恢复。
	if a.bossKeyHidden {
		a.restoreBossKeyWindows()
	}
	// 主窗口已经关了，但详情 / 其它窗口还开着：a.win 只是后台结果的出口，
	// 不能把它当主窗口硬拉到前台。重开一扇真正的主窗口，其它窗口照旧留着。
	if a.mainClosed {
		a.openMainWindow()
		return
	}
	win := a.win
	if win == nil {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
	win.Invalidate()
}

// startLogin 是「登录」入口：重新授权用的也是这唯一的会话。
func (a *app) startLogin() { a.startLoginWithScopes(nil) }

// startLoginFromPage 是登录回退页上的「打开浏览器授权」。
func (a *app) startLoginFromPage() {
	a.startLoginWithScopes(a.pendingAuthScopes())
}

// logoutAccount 退出登录：清掉令牌，主窗口留在登录页。退出前先记下账号，
// 异步清掉这个账号专属的信息流缓存（动态等私有列表），不让下个账号读到。
func (a *app) logoutAccount() {
	name := ""
	if a.auth != nil {
		name = a.auth.username()
	}
	a.auth.Logout()
	if a.kv != nil && name != "" {
		user := strings.ToLower(name)
		// 信息流缓存与通知里的本地记账都按账号存，退账号时一起清掉，
		// 免得下个账号看到上一账号回过、打赏过的内容。
		prefixes := []string{feedCachePrefix + user + ":", notifActionPrefix + user + ":"}
		go func() {
			if _, err := a.kv.clearPrefixes(prefixes...); err != nil {
				log.Printf("清理账号缓存失败：%v", err)
			}
		}()
	}
}

// openSignup 打开带邀请码的 2Libra 注册页：注册在网页完成，应用内不做。未
// 登录用户点「注册」直接打开系统浏览器，注册成功后再回应用里「登录」授权。
func (a *app) openSignup() {
	a.srv.OpenURL(signupURL) // URL 服务在 UI 线程调用
}

// startLoginWithScopes 是上面那条流程的唯一实现：额外 scope 来自全局授权
// 弹窗登记的缺失权限，普通登录传 nil 只申请默认范围。
func (a *app) startLoginWithScopes(scopes []string) {
	// 一次只允许一次授权在等回调：BeginScopes 会取消上一次，迟到的回调不会
	// 把新一次授权顶掉。
	authorizeURL, err := a.auth.BeginScopes(context.Background(), scopes)
	if err != nil {
		a.cancelAuthGate("无法开始授权：" + err.Error())
		a.pageName = "login"
		return
	}
	a.loginPending = true
	a.loginMsg = "已在浏览器打开授权页，同意后会自动跳回。"
	a.status = a.loginMsg
	a.srv.OpenURL(authorizeURL) // URL 服务在 UI 线程调用
}

// cancelLogin 放弃本次授权：AuthManager 丢掉 PKCE 会话，界面回到未登录。
// 如果这次授权是为被中断的调用发起的，授权状态也一并清掉。
func (a *app) cancelLogin() {
	a.auth.Cancel()
	a.loginPending = false
	if a.hasPendingAuthorization() {
		a.cancelAuthGate("已取消授权")
		return
	}
	a.loginMsg = "已取消登录"
	a.status = a.loginMsg
}
