package main

import (
	"sort"
	"strconv"
	"strings"
)

// 表态消息的合并视图：服务端按表情分别给计数和点名，这里把同一条内容上的
// 表态合成「表情 + 去重后的人名」，供通知列表行与系统通知共用。

// notificationReactionUser 是给这条内容表态的一个人；头像地址可能为空，界面
// 退回按昵称生成的图案。
type notificationReactionUser struct {
	Name   string
	Avatar string
	Badges []badgeInfo
	IsPro  bool
}

// notificationReactionGroup 是一种表情的表态计数。
type notificationReactionGroup struct {
	Emoji string
	Count int
}

// notificationReactionNamesMax 是一条表态消息里最多点名几个人；多出来的人用
// 「等 N 人」概括，不把昵称铺满整行。
const notificationReactionNamesMax = 3

// notificationReactionOverview 是一条表态消息合并后的视图。服务端按表情分别
// 给计数和点名，同一个人可以用好几种表情；按表情分开展示就得把同一个名字写
// 好几遍（旧写法是「👍1（@张三）· 😂1（@张三）」）。这里把表情合成一组、人名
// 去重，界面才写得出一句「👍 😂 张三」。
type notificationReactionOverview struct {
	Groups []notificationReactionGroup // 每种表情一条，按表情排序
	People []notificationReactionUser  // 去重后的表态人，按首次出现排序
	Total  int                         // 各表情计数之和
	// Records 是 relations 里逐条表态的条数。Total 比它多说明服务端只给了部分
	// 点名（relations 被截断），界面据此补一句「等 N 人」，而不是假装已经点全。
	Records int
}

// notificationReactionOverviewOf 把 payload.relations（逐条表态，可能带头像）
// 与 payload.reactions（服务端计数）汇总成合并视图：两个来源都要认，前者给出
// 人名与头像，后者给出 relations 可能截断后的真实次数。
func notificationReactionOverviewOf(p object) notificationReactionOverview {
	var out notificationReactionOverview
	if p == nil {
		return out
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	var order []string
	note := func(emoji string) {
		if _, ok := counts[emoji]; !ok {
			order = append(order, emoji)
		}
	}
	for _, raw := range rawArray(p["relations"]) {
		r := asObject(raw)
		if r == nil {
			continue
		}
		emoji := r.str("emoji")
		if emoji == "" {
			continue
		}
		note(emoji)
		counts[emoji]++
		out.Records++
		name := r.str("username")
		if name == "" || seen[name] {
			// 同一个人的第二条表态只算次数，不再写一遍名字。
			continue
		}
		seen[name] = true
		out.People = append(out.People, notificationReactionUser{
			Name:   name,
			Avatar: authorAvatar(r),
			Badges: decodeBadges(r),
			IsPro:  r.flag("is_pro", "isPro"),
		})
	}
	if ro := p.sub("reactions"); ro != nil {
		for emoji, raw := range ro {
			n := rawInt(raw)
			if emoji == "" || n <= 0 {
				continue
			}
			note(emoji)
			counts[emoji] = n
		}
	}

	sort.Strings(order)
	for _, emoji := range order {
		if c := counts[emoji]; c > 0 {
			out.Groups = append(out.Groups, notificationReactionGroup{Emoji: emoji, Count: c})
			out.Total += c
		}
	}
	return out
}

// notificationReactionOthers 返回还要用「等 N 人」概括的人数，两名以内的表态
// 用不着它：点名超过上限时按点到的真实人数算，relations 被截断（少于计数）
// 时退回用计数，都看不出还有别人时返回 0。
func notificationReactionOthers(o notificationReactionOverview, shown int) int {
	if len(o.People) > shown {
		return len(o.People)
	}
	if o.Records > 0 && o.Total > o.Records {
		return o.Total
	}
	return 0
}

// notificationReactionText 是合并视图的一行纯文本，原生通知用：表情合在一起，
// 人名用顿号相连、只写一遍，剩下的人用「等 N 人」收尾，不套括号。
func notificationReactionText(o notificationReactionOverview) string {
	names := o.People
	if len(names) > notificationReactionNamesMax {
		names = names[:notificationReactionNamesMax]
	}
	var parts []string
	for _, g := range o.Groups {
		if g.Count > 1 {
			parts = append(parts, g.Emoji+strconv.Itoa(g.Count))
			continue
		}
		parts = append(parts, g.Emoji)
	}
	text := strings.Join(parts, " ")
	if len(names) == 0 {
		return text
	}
	list := make([]string, len(names))
	for i, u := range names {
		list[i] = "@" + u.Name
	}
	who := strings.Join(list, "、")
	if others := notificationReactionOthers(o, len(names)); others > 0 {
		who += " 等 " + strconv.Itoa(others) + " 人"
	}
	if text == "" {
		return who
	}
	return text + " " + who
}
