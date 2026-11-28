package app

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// The window is laid out as Douyin's own, with less in it: a floating dock
// down the left (引力场, 精选, 推荐, 关注…), the search field centered along
// the top, and under it a grid of covers or the video playing. The components
// are MySpotify's: its buttons, its rows, its type sizes.

const (
	// barGutter is the room a scroll keeps clear for its bar, which MyGo
	// draws over the content 3 to 9 DIPs in from the edge: a list whose rows
	// keep this much clear themselves needs none.
	barGutter    = 12
	topBarHeight = 56
)

// pal is the window's colors, light or dark as the user chose (a.view sets
// it as each frame starts); vid is what sits over a video, always dark.
var pal, vid = darkPal, palette{
	bg:       ui.Hex("#161823"),
	raised:   ui.Hex("#21232e"),
	popover:  ui.Hex("#252632"),
	text:     ui.RGBA(255, 255, 255, 0.92),
	muted:    ui.RGBA(255, 255, 255, 0.6),
	faint:    ui.RGBA(255, 255, 255, 0.36),
	strong:   white,
	hairline: ui.RGBA(255, 255, 255, 0.08),
	hover:    ui.RGBA(255, 255, 255, 0.06),
	press:    ui.RGBA(255, 255, 255, 0.1),
	accent:   ui.Hex("#fe2c55"),
}

var appFont = func() string {
	if runtime.GOOS == "darwin" {
		return "system-ui"
	}
	return "MiSans, system-ui, Microsoft YaHei UI"
}()

var (
	white      = ui.RGB(255, 255, 255)
	baseDark   = *ui.DarkTheme()
	baseLight  = *ui.LightTheme()
)

func (a *app) view(c *ui.Context) {
	a.lastViewAt = a.now()
	pal = paletteFor(a.orbitIsDark(), a.mode)
	t := onOff(pal.dark, baseDark, baseLight)
	t.Background, t.Text, t.TextMuted = ui.Color{}, pal.text, pal.muted
	if a.win != nil && a.winBg != pal.bgHex { // what shows as the window resizes, before a frame
		a.winBg = pal.bgHex
		a.win.SetBackgroundColor(pal.bgHex)
	}
	var p *page
	if a.mode == modeDouyin {
		p = a.cur()
		a.syncLiveRoom(p)
	}
	giftOpen := a.mode == modeDouyin && a.liveChat != nil && a.liveChat.gifts.open
	a.mainVideo.begin(a.win)
	defer a.mainVideo.end()
	if a.mode == modeHongguo {
		a.mainVideo.off = !a.hgPlaying() || a.settingsOpen || a.upd.dialogOpen || a.brandMenuOpen
	} else {
		a.mainVideo.off = giftOpen || a.group.open || a.picViewer.open || a.upd.dialogOpen || a.loginOpen && a.login.verify && a.web.v != nil
	}
	defer a.syncAwake()
	t.Accent, t.AccentText = pal.accent, white
	t.Inverse, t.InverseText = onOff(pal.dark, white, ui.Hex("#11141e")), onOff(pal.dark, ui.Hex("#11141e"), white) // toasts': by default the text is the Background, clear here
	t.Selection = pal.accent.Alpha(0.35)
	t.Font = appFont
	c.SetTheme(&t)
	defer a.img.sweep()
	defer a.saveSettings()

	liveInputFocused := a.mode == modeDouyin && a.liveChat != nil && c.Focused(a.liveChat.input)
	commentInputFocused := a.mode == modeDouyin && a.sheet != nil && !a.sheet.related && (c.Focused(a.sheet.draft.input) || a.sheet.draft.emojiOpen)
	settingsInputFocused := c.Focused(a.hgSignerURLBox) || c.Focused(a.hgSignerTokenBox)
	hgSearchFocused := a.mode == modeHongguo && a.hg != nil && c.Focused(a.hg.searchBox)
	modalOpen := a.settingsOpen || a.upd.dialogOpen || a.loginOpen || a.group.open || a.picViewer.open || giftOpen
	textFocused := liveInputFocused || commentInputFocused || settingsInputFocused || hgSearchFocused || c.Focused(a.searchBox) || c.Focused(a.shareBox) || c.Focused(a.dmBox)
	if !modalOpen && !textFocused {
		c.OnShortcut(ui.Cmd, ui.Key1, func() { a.switchMode(modeDouyin) })
		c.OnShortcut(ui.Cmd, ui.Key2, func() { a.switchMode(modeHongguo) })
	}
	if a.mode == modeDouyin && !giftOpen && !a.picViewer.open && !a.upd.dialogOpen && !liveInputFocused && !commentInputFocused {
		c.OnShortcut(0, ui.KeyDown, func() { a.step(1) })
		c.OnShortcut(0, ui.KeyUp, func() { a.step(-1) })
	}
	if a.hgPlaying() && !modalOpen && !textFocused {
		c.OnShortcut(0, ui.KeyDown, func() { a.hgStepEpisode(1) })
		c.OnShortcut(0, ui.KeyUp, func() { a.hgStepEpisode(-1) })
	}
	c.OnShortcut(0, ui.KeyEscape, a.escape)
	root := ui.Box(c).Fill()
	if a.mode == modeDouyin && !giftOpen && !a.picViewer.open && !a.upd.dialogOpen && !liveInputFocused && !commentInputFocused && !c.Focused(a.searchBox) && !c.Focused(a.shareBox) && !c.Focused(a.dmBox) {
		// Space pauses wherever the focus is, as in MySpotify: on the box
		// around everything it comes before a button the pointer focused,
		// which would take it as a click; on the window, as nothing has
		// the focus.
		root.OnShortcut(0, ui.KeySpace, a.toggle)
		c.OnShortcut(0, ui.KeySpace, a.toggle)
	}
	if a.hgPlaying() && !modalOpen && !textFocused {
		root.OnShortcut(0, ui.KeySpace, a.hgTogglePlay)
		c.OnShortcut(0, ui.KeySpace, a.hgTogglePlay)
	}
	root.Children(func() {
		if a.mode == modeHongguo {
			a.hgView(c)
			return
		}
		if chat := a.liveChat; chat != nil && chat.view != nil {
			ui.WebView(c.Key("live-web"), chat.view).Absolute().Top(0).Left(0).Size(4, 4).ZIndex(-3)
		}
		if a.web.v != nil && a.web.layout && !a.loginOpen { // the login lays it out itself
			// Laid out for a script, under the app: the rows paint over it.
			ui.WebView(c.Key("bg-web"), a.web.v).Absolute().Top(0).Left(0).Right(0).Bottom(0).ZIndex(-2)
		}
		a.mainVideo.background(c, pal.bg)
		if a.theater && p.plays() { // 网页全屏: the video filling the window, its comments beside it once opened
			ui.Row(c.Key("theater-row")).Fill().AlignItems(ui.Stretch).Children(func() {
				a.stage(c, p)
				if a.sheet != nil {
					ui.Row(c.Key("theater-comments")).Padding(16, 16, 16, 0).AlignItems(ui.Stretch).Children(func() { a.commentPanel(c, a.sheet) })
				}
			})
			return
		}
		a.chrome(c, p) // first: the focus comes to the dock first; it is drawn over the page
		if a.isHome(p) {
			a.orbitView(c)
			return
		}
		ui.Row(c.Key("main-row")).Fill().AlignItems(ui.Stretch).Children(func() {
			ui.Column(c.Key("main")).Grow(1).Children(func() {
				a.topBar(c, p)
				ui.Column(c.Key("main-body")).Grow(1).PaddingStart(contentLeft).Children(func() {
					if !p.plays() {
						switch {
						case p == a.picks:
							a.tabsRow(c)
						case p == a.follow:
							a.followsRow(c)
						case a.isMine(p):
							a.mineHeader(c)
						case p.user != nil:
							a.profileHeader(c, *p.user, false)
						case len(p.users) > 0:
							a.usersRow(c.Key("users"), p.users)
						}
					}
					ui.Row(c).Grow(1).Padding(0, 16, 16, 0).Gap(16).AlignItems(ui.Stretch).Children(func() {
						if p.plays() {
							a.stage(c, p)
						} else {
							a.grid(c, p)
						}
						switch {
						case a.notes != nil:
							a.notePanel(c, a.notes)
						case a.dms != nil:
							a.dmPanel(c, a.dms)
						case a.sheet != nil && p.plays():
							a.commentPanel(c, a.sheet)
						case a.liveChat != nil && !a.liveChat.hidden && !a.clear:
							a.liveMessagePanel(c, a.liveChat)
						}
					})
				})
			})
		})
	})
	if a.mode == modeDouyin && c.Focused(a.searchBox) && !a.isHome(p) {
		a.searchList(c)
	}
	if a.mode == modeHongguo && a.hg != nil && c.Focused(a.hg.searchBox) && !a.isHGOrbit() {
		a.hgSearchList(c)
	}
	a.brandMenu(c, a.brandMenuLeft())
	a.settingsDialog(c)
	a.updateDialog(c)
	if a.mode == modeDouyin {
		a.commentGroupDialog(c)
		a.picViewerDialog(c)
		if a.liveChat != nil && a.liveChat.gifts.open && p.idx < len(p.list) {
			a.liveGiftDialog(c, a.liveChat, p.list[p.idx].v.Author)
		}
		a.loginPanel(c)
	}
	if a.toast != "" {
		c.Toast(a.toast)
		a.toast = ""
	}
	if a.mode == modeDouyin && a.pip != nil { // 小窗 follows what this window plays
		a.pip.Invalidate()
	}
}

// searchField is where the search field sits in the window: its left edge
// and width, centered over the content, clear of the buttons at the right.
func (a *app) searchField(c *ui.Context) (left, width float32) {
	w, _ := c.Size()
	rightReserve := float32(290)
	if a.showUpdatePill() {
		if w < 1080 {
			rightReserve = 360
		} else {
			rightReserve = 415
		}
	}
	width = min(460, w-contentLeft-2*rightReserve)
	if width >= 220 {
		return contentLeft + (w-contentLeft-width)/2, width
	}
	width = min(460, max(160, w-contentLeft-rightReserve-150))
	return w - rightReserve - width, width
}

// searchList drops from the focused search field: the hot search list's
// first ten while it is empty, what Douyin suggests for what is typed once
// something is; a press searches for one. A press, not a click: the field
// loses the focus as it is pressed, which takes the list away before a release.
func (a *app) searchList(c *ui.Context) {
	q := strings.TrimSpace(a.query)
	var words []string
	switch {
	case q == "":
		for _, h := range a.hot {
			words = append(words, h.Word)
		}
	case q == a.sugFor:
		words = a.sugs
	}
	words = words[:min(10, len(words))]
	if len(words) == 0 {
		return
	}
	left, width := a.searchField(c)
	ui.Column(c.Key("hot")).Absolute().Top(52).Left(left).Width(width).Padding(8, 6).Radius(12).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).Children(func() {
		if q == "" {
			ui.Text(c, "抖音热搜").FontSize(12).FontWeight(600).TextColor(pal.faint).Margin(2, 10, 6, 10)
		}
		for i, w := range words {
			row := ui.Row(c.Key(w)).Height(34).PaddingX(10).Gap(10).Radius(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(w)
			row.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.query = w
					a.search(w)
					return true
				}
				return false
			})
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.Children(func() {
				if q != "" {
					ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
					ui.Text(c, w).FontSize(13.5).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					return
				}
				rank, color := fmt.Sprint(i), pal.faint
				switch {
				case i == 0:
					rank, color = "顶", pal.accent
				case i <= 3:
					color = ui.Hex("#ff9f43")
				}
				ui.Text(c, rank).FontSize(13).FontWeight(700).TextColor(color).Width(20)
				ui.Text(c, w).FontSize(13.5).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if v := a.hot[i].Value; v > 0 {
					ui.Text(c, count(v)).FontSize(11.5).TextColor(pal.faint)
				}
			})
		}
	})
}

// followsRow runs along the top of 关注: the accounts followed, each a
// picture over its name, which opens its videos.
func (a *app) followsRow(c *ui.Context) {
	if a.followMsg != "" {
		ui.Text(c, a.followMsg).FontSize(12).TextColor(pal.faint).Margin(4, 24, 8, 24)
		return
	}
	a.usersRow(c.Key("follows"), a.follows)
}

// usersRow is accounts in a row, each a picture over its name, which opens
// its videos: the ones followed atop 关注, the ones found atop a search.
func (a *app) usersRow(c *ui.Context, us []dy.User) {
	if len(us) == 0 {
		return
	}
	ui.ScrollHorizontal(c).Height(84+barGutter).Padding(0, 18, barGutter, 18).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, u := range us {
			b := ui.ButtonBase(c.Key("u:"+u.ID)).Column().Width(68).Padding(6, 2).Gap(6).Radius(10).AlignItems(ui.Center).FocusRing(false).Label(u.Name)
			if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				a.avatar(c, pal, u.Avatar, u.Name, 44)
				ui.Text(c, u.Name).FontSize(11.5).TextColor(pal.muted).SingleLine().MaxWidth(64)
			})
			if b.Clicked() {
				a.openAuthor(a.cur(), u.Name, u.ID)
			}
		}
	})
}

// mineHeader tops 我的: the user's profile, and the tabs of their videos,
// likes, saves and watch history.
func (a *app) mineHeader(c *ui.Context) {
	a.profileHeader(c, a.me, true)
	ui.Row(c).Height(40).PaddingX(24).Gap(26).AlignItems(ui.Center).Children(func() {
		for _, name := range mineTabs {
			on := name == a.mineTab
			b := ui.ButtonBase(c.Key("mine:" + name)).Column().Gap(5).AlignItems(ui.Center).FocusRing(false).Label(name)
			b.Children(func() {
				color, weight := pal.muted, 500
				switch {
				case on:
					color, weight = pal.strong, 700
				case b.Hovered():
					color = pal.text
				}
				ui.Text(c, name).FontSize(15).FontWeight(weight).TextColor(color).SingleLine()
				bar := ui.Box(c).Width(16).Height(3).Radius(2)
				if on {
					bar.Background(pal.accent)
				}
			})
			if b.Clicked() { // the tab shown: refreshed
				a.showMine(name)
			}
		}
	})
}

// profileHeader is an account's picture, name, follow button (on others'
// profiles), counts, 抖音号 and region where known, and signature.
func (a *app) profileHeader(c *ui.Context, u dy.User, isSelf bool) {
	ui.Row(c).Padding(6, 24, 14, 24).Gap(18).AlignItems(ui.Center).Children(func() {
		a.avatar(c, pal, u.Avatar, u.Name, 72)
		ui.Column(c).Gap(8).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, u.Name).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine().Shrink(1).MinWidth(0)
				if !isSelf && u.ID != "" && u.ID != a.me.ID {
					status := a.followStatus(u.ID, u.FollowStatus)
					busy := a.followBusy[u.ID]
					followed := status > 0
					label := "关注"
					if status == 2 {
						label = "互相关注"
					} else if followed {
						label = "已关注"
					}
					fb := ui.ButtonBase(c.Key("profile-follow:" + u.ID)).Height(32).PaddingX(16).Gap(5).Radius(8).
						AlignItems(ui.Center).FocusRing(false).Label(onOff(followed, "取消关注", "关注"))
					if followed {
						text := label
						if fb.Hovered() && !busy {
							text = "取消关注"
						}
						fb.Background(onOff(fb.Hovered(), pal.press, pal.hover)).Border(1, pal.pillBorder).Children(func() {
							ui.Text(c, text).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
						})
					} else {
						fb.Background(onOff(fb.Hovered(), pal.accent.Alpha(0.9), pal.accent)).Children(func() {
							ui.Icon(c, iconPlus).Size(13, 13).TextColor(white)
							ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(white).SingleLine()
						})
					}
					if busy {
						fb.Opacity(0.55)
					} else if fb.Clicked() {
						a.toggleFollow(u.ID, u.UID, u.Name, u.FollowStatus)
					}
				}
			})
			ui.Row(c).Gap(18).Children(func() {
				for _, kv := range [][2]string{{"关注", count(u.Following)}, {"粉丝", count(u.Followers)}, {"获赞", count(u.Liked)}} {
					ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, kv[0]).FontSize(13).TextColor(pal.muted)
						ui.Text(c, kv[1]).FontSize(15).FontWeight(700).TextColor(pal.text)
					})
				}
			})
			var ids []string
			if u.Handle != "" {
				ids = append(ids, "抖音号："+u.Handle)
			}
			if u.Place != "" {
				ids = append(ids, "IP属地："+u.Place)
			}
			if len(ids) > 0 {
				ui.Text(c, strings.Join(ids, "   ")).FontSize(12).TextColor(pal.faint).SingleLine()
			}
			if u.Signature != "" {
				// On one line: a signature's blank lines would leave the second empty but for its ellipsis.
				ui.Text(c, strings.Join(strings.Fields(u.Signature), " ")).FontSize(12.5).TextColor(pal.faint).MaxLines(2)
			}
		})
	})
}

// avatar is an account's picture in a circle, or its name's first character
// while it loads, in p's colors: vid's over a video.
func (a *app) avatar(c *ui.Context, p palette, url, name string, size float32) {
	box := ui.Box(c).Size(size, size).Radius(size / 2).Clip().Background(p.press).Center()
	box.Children(func() {
		if bmp := a.img.getSized(url, avatarEdge); bmp != nil {
			ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
			return
		}
		ch := "?"
		if r := []rune(name); len(r) > 0 {
			ch = strings.ToUpper(string(r[0]))
		}
		ui.Text(c, ch).FontSize(size * 0.44).FontWeight(600).TextColor(p.muted)
	})
}

// topBar holds the way back with the page's name, and the search field in
// the middle; it drags the window. The buttons at its right are chrome's.
func (a *app) topBar(c *ui.Context, p *page) {
	ui.Row(c).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).AlignItems(ui.Center).DragWindow().Children(func() {
		if len(a.pages) > 1 || p.grid && p.playing {
			if iconButton(c.Key("back"), iconBack, 18, pal.muted, "返回").Clicked() {
				a.back()
			}
		}
		if a.pages[0] != p || p.grid && p.playing {
			ui.Text(c, p.title).FontSize(15).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(220)
		} else { // a root, which the dock names: the mark, where 引力场 has it
			a.brandSwitcher(c)
		}
		left, fieldW := a.searchField(c)
		field := ui.Row(c).Absolute().Top(10).Left(left).Width(fieldW).Height(36).Radius(12).PaddingStart(14).
			AlignItems(ui.Center).Background(pal.searchTint).Shadow(0, 6, 18, -8, pal.searchShadow)
		if c.Focused(a.searchBox) {
			field.Border(1, pal.focusBorder)
		} else {
			field.Border(1, pal.searchBorder)
		}
		field.Children(func() {
			in := ui.TextInputBase(c.Key("search"), &a.query).Bind(&a.searchBox).Grow(1).
				Placeholder("搜索你感兴趣的内容").FontSize(13.5).Label("搜索")
			if in.Submitted() {
				a.search(a.query)
			} else if in.Changed() {
				a.suggest()
			}
			ui.Box(c).Width(1).Height(16).Background(pal.hairline)
			b := ui.ButtonBase(c.Key("go")).Height(34).PaddingX(14).Gap(6).AlignItems(ui.Center).FocusRing(false).Label("搜索按钮").Radius(0, 10, 10, 0)
			if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				ui.Icon(c, iconSearch).Size(15, 15).TextColor(pal.text)
				ui.Text(c, "搜索").FontSize(13.5).FontWeight(600).TextColor(pal.text)
			})
			if b.Clicked() {
				a.search(a.query)
			}
		})
	})
}

// tabsRow is 精选's categories, the one shown marked, scrolling sideways
// where the window is too narrow for them.
func (a *app) tabsRow(c *ui.Context) {
	ui.ScrollHorizontal(c.Key("tabs")).Height(40+barGutter).Padding(0, 24, barGutter, 24).Gap(22).AlignItems(ui.Center).Children(func() {
		for _, t := range dy.Tabs {
			b := ui.ButtonBase(c.Key(t.Name)).Column().Gap(5).AlignItems(ui.Center).FocusRing(false).Label(t.Name)
			on := t.ID == a.tab
			b.Children(func() {
				color := pal.muted
				switch {
				case on:
					color = pal.strong
				case b.Hovered():
					color = pal.text
				}
				weight := 500
				if on {
					weight = 700
				}
				ui.Text(c, t.Name).FontSize(15).FontWeight(weight).TextColor(color).SingleLine()
				bar := ui.Box(c).Width(16).Height(3).Radius(2)
				if on {
					bar.Background(pal.accent)
				}
			})
			if b.Clicked() { // the tab shown: refreshed
				a.showTab(t.ID)
			}
		}
	})
}

// coverShape is the shape Douyin crops a list's covers to, which the grid's
// cards take whole rather than crop them again: Douyin's 横封面 in 精选,
// search and series; its 竖封面 in a profile's lists (作品, 喜欢, 收藏, 观看历史,
// 稍后再看); a live room's own picture in 直播.
type coverShape uint8

const (
	landscapeCovers coverShape = iota // 4:3
	portraitCovers                    // 3:4
	liveCovers                        // 16:9
)

// ratio is a card's cover, width over height.
func (s coverShape) ratio() float32 {
	switch s {
	case portraitCovers:
		return 3.0 / 4
	case liveCovers:
		return 16.0 / 9
	}
	return 4.0 / 3
}

// minWidth is a card's narrowest: an upright one shows as much as a wide
// one does narrower, and a row holds more of them.
func (s coverShape) minWidth() float32 {
	if s == portraitCovers {
		return 200
	}
	return 260
}

// grid is p's covers, as many columns as fit, loading more near its end. 精选's
// first video is a big card that plays, silent, as Douyin's does. Virtualized
// via ui.List so off-screen covers are not built or retained in memory.
func (a *app) grid(c *ui.Context, p *page) {
	w, _ := c.Size()
	inner := w - contentLeft - 24 - barGutter - 16 // the grid's padding, the row's
	if a.notes != nil || a.dms != nil {
		inner -= 360 + 16
	}
	cols := max(2, int((inner+16)/(p.covers.minWidth()+16)))
	colW := (inner - 16*float32(cols-1)) / float32(cols)
	// 精选's first video spans span columns and two rows; the next ones take
	// the rest of those two rows, side to a row.
	span, side, bigH := 0, 0, float32(0)
	if p == a.picks && cols >= 3 && len(p.list) > 0 {
		bigH = 2*(colW/p.covers.ratio()+63) + 26
		span = bigSpan(cols, colW, bigH)
		side = cols - span
	}
	hasBig := span > 0
	nCardRows := 0
	if hasBig {
		nCardRows = 1
		if rem := len(p.list) - 1 - 2*side; rem > 0 {
			nCardRows += (rem + cols - 1) / cols
		}
	} else if len(p.list) > 0 {
		nCardRows = (len(p.list) + cols - 1) / cols
	}
	totalRows := nCardRows + 1 // trailing status/footer row
	p.gridList.KeepOffset = true
	p.gridList.Key = func(row int) any {
		if row == nCardRows {
			return "foot"
		}
		if hasBig && row == 0 {
			return "big"
		}
		return row
	}
	var viewport ui.Element
	viewport = ui.List(c.Key("grid:"+p.title), &p.gridList, totalRows, func(row int) {
		if row >= nCardRows-2 && !p.done {
			a.more(p)
		}
		if row == nCardRows {
			text := ""
			switch {
			case p.msg != "":
				text = p.msg
			case p.fetching:
				text = "载入中…"
			case p.done && len(p.list) == 0:
				text = "没有结果"
			case p.done:
				text = "没有更多了"
			}
			ui.Row(c.Key("grid-foot")).Padding(24, 0, 32, 0).Justify(ui.Center).Children(func() {
				ui.Text(c, text).FontSize(12.5).TextColor(pal.faint)
			})
			return
		}
		if hasBig && row == 0 {
			// Grown by their widths, the big card and the cards beside it line
			// up with the columns under them.
			ui.Row(c).Padding(0, barGutter, 26, 24).Gap(16).AlignItems(ui.Stretch).Children(func() {
				a.bigCard(c.Key("0"), p, p.list[0], spanWidth(span, colW), bigH, viewport)
				ui.Column(c.Key("side")).Grow(spanWidth(side, colW)).Basis(0).MinWidth(0).Gap(26).Children(func() {
					for r := range 2 {
						ui.Row(c.Key(fmt.Sprint("side", r))).Gap(16).AlignItems(ui.Start).Children(func() {
							for j := range side {
								if idx := 1 + r*side + j; idx < len(p.list) {
									a.card(c.Key(fmt.Sprint(idx)), p, idx, p.list[idx]).Grow(1).Basis(0).MinWidth(0)
								} else {
									ui.Box(c).Grow(1).Basis(0).MinWidth(0)
								}
							}
						})
					}
				})
			})
			return
		}
		start := row * cols
		if hasBig {
			start = 1 + 2*side + (row-1)*cols
		}
		ui.Row(c).Padding(0, barGutter, 26, 24).Gap(16).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(p.list) {
					a.card(c.Key(fmt.Sprint(idx)), p, idx, p.list[idx]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(4, 0, 0, 0)
}

// bigSpan is how many of cols columns colW wide 精选's big card spans, h
// high: those that make it the nearest to 16:9, two at least and one left
// for the cards beside it, which a window of the usual size shows with it.
func bigSpan(cols int, colW, h float32) int {
	off := func(n int) float32 { d := spanWidth(n, colW) - h*16/9; return max(d, -d) }
	best := 2
	for n := 3; n < cols; n++ {
		if off(n) < off(best) {
			best = n
		}
	}
	return best
}

// spanWidth is n columns colW wide and the gaps between them.
func spanWidth(n int, colW float32) float32 { return float32(n)*colW + 16*float32(n-1) }

// card is a video in the grid: its cover with its likes and length, its text
// in two lines, and its author and day.
func (a *app) card(c *ui.Context, p *page, i int, s *slot) ui.Element {
	v := s.v
	b := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(v.Desc)
	b.Children(func() {
		cover := ui.Box(c).AspectRatio(p.covers.ratio()).Radius(10).Clip().Background(pal.well)
		cover.Children(func() {
			if bmp := a.img.getSized(v.Cover, coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
			if b.Hovered() {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.06))
			}
			if v.Live != nil {
				liveBadge(c)
			} else if p.authorID != "" && v.Pinned {
				ui.Row(c).Absolute().Top(8).Left(8).Height(20).PaddingX(8).Radius(5).AlignItems(ui.Center).Background(ui.Hex("#f9cc66")).Children(func() {
					ui.Text(c, "置顶").FontSize(11).FontWeight(700).TextColor(vid.bg)
				})
			}
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(18, 10, 7, 10).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180).Children(func() {
				if v.Live != nil {
					ui.Text(c, v.Live.Viewers+" 人在看").FontSize(12).FontWeight(500).TextColor(white)
					return
				}
				ui.Icon(c, iconHeart).Size(13, 13).TextColor(white)
				ui.Text(c, count(v.Likes)).FontSize(12).FontWeight(500).TextColor(white).Margin(0, 0, 0, 4).Grow(1)
				ui.Text(c, clock(v.Duration)).FontSize(12).FontWeight(500).TextColor(white)
			})
		})
		title := ui.Text(c, v.Desc).FontSize(14).TextColor(pal.text).MaxLines(2)
		if b.Hovered() {
			title.TextColor(pal.strong)
		}
		ui.Text(c, byline(v)).FontSize(12).TextColor(pal.faint).SingleLine()
	})
	if b.Hovered() {
		a.img.get(v.Poster) // what the stage shows until the video does, there as it is clicked
	}
	if b.Clicked() {
		a.play(p, i)
	}
	return b
}

// bigCard is 精选's first video, width by height, playing silent once
// loaded, its cover until then, with its author and text over it. A card
// wider than 4:3 takes the 16:9 cover 精选 has for most videos: its 4:3
// one would be stretched across it more than twice.
func (a *app) bigCard(c *ui.Context, p *page, s *slot, width, height float32, viewport ui.Element) {
	v := s.v
	cover := v.Cover
	if v.WideCover != "" && width/height > 4.0/3 {
		cover = v.WideCover
	}
	b := ui.ButtonBase(c).Grow(width).Basis(0).MinWidth(0).Height(height).Radius(12).Clip().Background(ui.RGB(0, 0, 0)).FocusRing(false).Label(v.Desc)
	if nativePlayer(s.vp) {
		b.Background(ui.Color{})
	}
	b.Children(func() {
		if s.vp != nil {
			a.mainVideo.video(c, s.vp, true, viewport, 12).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
		}
		if !videoPictureReady(s.vp) {
			a.playbackCover(c, a.img.getSized(cover, wideCoverEdge), ui.Cover)
		}
		if v.Live != nil {
			liveBadge(c)
		}
		ui.Column(c).Absolute().Left(0).Right(0).Bottom(0).Padding(60, 18, 16, 18).Gap(6).
			Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.6), 180).Children(func() {
			ui.Text(c, byline(v)).FontSize(15).FontWeight(700).TextColor(white)
			ui.Text(c, v.Desc).FontSize(13.5).TextColor(ui.RGBA(255, 255, 255, 0.85)).MaxLines(2)
		})
	})
	if b.Clicked() {
		a.play(p, 0)
	}
}

// controlsHideAfter is how long the bottom playback bar stays visible after
// pointer activity or switching to a video before fading out during playback.
const controlsHideAfter = 2500 * time.Millisecond

// stage is p's current video, with its author and text over its foot, the
// play controls along its bottom and its actions down its right side. All of
// it takes the wheel, which steps through the list; the picture takes
// clicks, which pause. Not the stage: a handler there would take the press
// from the buttons over the picture.
func (a *app) stage(c *ui.Context, p *page) {
	box := ui.Box(c.Key("stage")).Grow(1).Radius(12).Clip().Background(ui.RGB(0, 0, 0))
	if p.idx < len(p.list) && !a.listen && !a.pipOn && nativePlayer(p.list[p.idx].vp) {
		box.Background(ui.Color{})
	}
	box.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.Momentum || ev.DY == 0 {
			return false
		}
		// A trackpad swipe is a stream of scrolls, which may last past step's
		// 400 ms: the ones closer than 200 ms are the same swipe, one step.
		if ev.Precise {
			same := ev.Time.Sub(a.swipeAt) < 200*time.Millisecond
			a.swipeAt = ev.Time
			if same {
				return true
			}
		}
		if ev.DY > 0 {
			a.step(1)
		} else {
			a.step(-1)
		}
		return true
	})
	box.Children(func() {
		picture := ui.Box(c.Key("picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).HandleInput(func(ev ui.InputEvent) bool {
			switch {
			case ev.Kind == ui.InputPointerDown && ev.Button == 0:
				return true // taking the press is what brings its release here
			case ev.Kind == ui.InputPointerUp && !ev.Canceled && ev.Button == 0:
				a.toggle()
				return true
			}
			return false
		})
		if p.idx >= len(p.list) {
			f, text := p, "载入中…"
			if p.from != nil { // its source fetches
				f = p.from
			}
			switch {
			case f.msg != "":
				text = f.msg
			case f.done:
				text = "没有结果"
			}
			picture.Center().Children(func() {
				ui.Text(c, text).FontSize(13).TextColor(vid.muted)
			})
			return
		}
		s := p.list[p.idx]
		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-68
		overOverlay := over && !a.clear && a.stageHUD.overlayHovered
		pinned := a.paused || a.dragging || a.listen || a.pipOn ||
			a.qualityOpen || a.speedOpen || a.volumeOpen || a.dmSettingsOpen || a.moreOpen || a.shareOpen ||
			c.Focused(a.dmBox) || overBar || overOverlay
		wantControls, hideIn := a.stageHUD.want(s, now, px, py, over, pinned)
		if hideIn > 0 {
			c.After(hideIn)
		}
		targetAlpha := float32(0)
		if wantControls {
			targetAlpha = 1
		}
		alpha := box.AnimateTo("controls-alpha", targetAlpha, ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}

		picture.Children(func() {
			if s.vp != nil && a.listen { // 听抖音: the sound goes on, the picture gives way to the cover
				if bmp := a.img.get(s.v.Poster); bmp != nil {
					ui.Image(c, bmp).Fill().Fit(ui.Contain).Opacity(0.35)
				}
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(10).Children(func() {
					ui.Icon(c, iconHeadphones).Size(48, 48).TextColor(white)
					ui.Text(c, "听抖音中").FontSize(15).FontWeight(600).TextColor(white)
				})
			} else if s.vp != nil && a.pipOn { // playing in 小窗: a player shows in one place at a time
				if bmp := a.img.get(s.v.Poster); bmp != nil {
					ui.Image(c, bmp).Fill().Fit(ui.Contain).Opacity(0.3)
				}
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(14).Children(func() {
					ui.Icon(c, iconPip).Size(44, 44).TextColor(white)
					ui.Text(c, "小窗播放中").FontSize(15).FontWeight(600).TextColor(white)
					if ui.Button(c.Key("pip-back"), "回到这里播放").Clicked() {
						a.setPip(false)
					}
				})
			} else {
				if s.vp != nil {
					a.mainVideo.video(c, s.vp, false, ui.Element{}, 12).Fill().Fit(ui.Contain)
				}
				if !videoPictureReady(s.vp) {
					a.playbackCover(c, a.img.get(s.v.Poster), ui.Contain)
				}
			}
			a.slideIn(c, s, s.v.Poster, a.img, bounds.H)
			if a.paused && s.vp != nil {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})
		if !a.switchStream(s) {
			reconnecting := a.maintainPlayback(s, a.now())
			a.playbackStatus(c, s, reconnecting)
		}
		at := time.Duration(0)
		if s.vp != nil { // the sound's clock, or the picture's for a video without
			at = s.at()
			if s.v.Live == nil {
				if a.watch(s, at) { // after this frame, which is building the stage
					a.post(func() { a.lastNav = time.Time{}; a.step(1) })
				}
				a.loadDanmaku(s, at)
			}
		}
		if !a.clear && (s.v.Live == nil || !a.paused) {
			isLive := s.v.Live != nil && a.liveChat != nil
			clock := func(late time.Duration) time.Duration { // as at: the player's, read again as each frame paints, at the frame's time
				if s.vp == nil {
					return 0
				}
				return s.at() - time.Duration(float64(late)*a.playSpeed())
			}
			if isLive {
				started := a.liveChat.started
				clock = func(late time.Duration) time.Duration { return time.Since(started) - late }
			}
			a.danmakuLayer(c, "danmaku-layer", !a.paused, func(w, h float32, late time.Duration) ([]dmFlying, time.Duration) {
				if isLive {
					return flyDanmakuIn(a, &s.dm, s.danmaku, func(d dy.Danmaku) dy.Danmaku { return d }, clock(late), w, h, a.dmRealFlight())
				}
				flying, next := flyDanmakuArea(a, &s.dm, s.danmaku, func(d dy.Danmaku) dy.Danmaku { return d }, clock(late), w, h)
				if next > 0 {
					next = time.Duration(float64(next) / a.playSpeed())
				}
				return flying, next
			})
		}
		if s.vp != nil && !a.paused {
			c.After(500 * time.Millisecond) // the time moves on
		}
		overlayHovered := false
		if !a.clear { // 清屏: the video alone, the bar left to bring the rest back
			if a.caption(c, p, s, alpha, wantControls) {
				overlayHovered = true
			}
			if a.rail(c, p, s, bounds.H, alpha, wantControls) {
				overlayHovered = true
			}
		}
		a.stageHUD.overlayHovered = overlayHovered
		if overOverlay && !overlayHovered {
			c.After(controlsHideAfter)
		}
		a.controls(c, s, at, bounds.W, alpha, wantControls)
	})
}

func (a *app) playbackCover(c *ui.Context, bmp *ui.Bitmap, fit ui.Fit) {
	// Keep the cover above the native layer until that layer can display a frame.
	ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
		if bmp != nil {
			ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(fit).PassThrough()
		}
	})
}

// slide is a step from one video to the next (dir 1) or the last (-1): the
// one left, by its cover, goes off the way the wheel went as the one
// stepped to comes in behind it, as Douyin's do.
type slide struct {
	n    int    // which step, keying its element
	from string // the cover of the video left
	to   any    // what was stepped to, a *slot or a Hongguo episode's key: another showing, the slide is stale
	dir  int
}

const slideTime = 320 * time.Millisecond

// slideIn draws the step to what shows, to, whose cover from img is cover,
// over the picture (whose native layer cannot move) and h tall, until it is
// over; then the picture shows as it is.
func (a *app) slideIn(c *ui.Context, to any, cover string, img *images, h float32) {
	sl := a.slide
	if sl == nil || h <= 0 {
		return
	}
	if sl.to != to {
		a.slide = nil
		return
	}
	box := ui.Box(c.Key(fmt.Sprint("slide", sl.n))).Absolute().Top(0).Left(0).Right(0).Bottom(0).Clip().PassThrough()
	if started := ui.Local(box, "started", func() bool { return false }); !*started {
		box.Jump("t", 0)
		*started = true
	}
	t := box.AnimateTo("t", 1, ui.Animation{Duration: slideTime, Ease: func(x float32) float32 { return 1 - (1-x)*(1-x)*(1-x) }})
	if t >= 0.999 {
		a.slide = nil
		return
	}
	off := h * float32(sl.dir)
	box.Background(ui.RGB(0, 0, 0)).Children(func() {
		for _, it := range []struct {
			url string
			y   float32
		}{{sl.from, -off * t}, {cover, off * (1 - t)}} {
			page := ui.Box(c).Absolute().Left(0).Right(0).Top(it.y).Height(h)
			if bmp := img.get(it.url); bmp != nil {
				page.Children(func() { ui.Image(c, bmp).Fill().Fit(ui.Contain) })
			}
		}
	})
}

// listFade is how tall the foot of a list in a panel fades, and the room
// the list keeps at its end, so its last row scrolls clear of the fade.
const listFade = 24

// listFoot fades the foot of the list filling its parent into the panel's
// color, rather than cutting the row there in a hard line at the panel's
// edge. The scroll bar beside the list stays clear of it.
func listFoot(c *ui.Context) {
	ui.Box(c).Absolute().Left(0).Right(barGutter).Bottom(0).Height(listFade).ZIndex(1).
		Gradient(pal.raised.Alpha(0), pal.raised, 180).PassThrough()
}

func (a *app) playbackStatus(c *ui.Context, s *slot, reconnecting bool) {
	err := s.err
	if s.vp != nil && s.vp.Err() != nil {
		err = s.vp.Err()
	}
	if err == nil && !reconnecting {
		return
	}
	msg := "视频暂时无法播放"
	switch {
	case errors.Is(err, dy.ErrLiveEnded):
		msg = "主播已下播"
	case errors.Is(err, media.ErrNoSystemPlayer):
		msg = "系统缺少媒体功能，Windows N 版需安装 Media Feature Pack"
	case reconnecting && s.v.Live != nil:
		msg = "直播断流，正在自动重连…"
	case reconnecting:
		msg = "播放中断，正在自动恢复…"
	}
	ui.Column(c.Key("playback-status")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(12).PassThrough().Children(func() {
		ui.Text(c, msg).FontSize(14).TextColor(white).PassThrough()
		if ui.Button(c.Key("retry-video"), "重新加载").Clicked() {
			s.liveFreshAt, s.liveFrom = time.Time{}, 0
			a.release(s)
			a.prepare(s)
		}
	})
}

func (s *slot) clearDanmaku() {
	s.danmaku, s.dm = nil, dmField{}
}

// caption is the author, the day and the text, over the foot of the video;
// the fade keeps it readable over a bright frame. It fades with the controls
// and reports whether an interactive button inside it is hovered.
func (a *app) caption(c *ui.Context, p *page, s *slot, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	col := ui.Column(c.Key("caption")).Absolute().Left(0).Right(0).Bottom(0).Padding(64, 96, 44+18+6, 18).Gap(6). // clear of the bar and its progress
															Opacity(alpha).Translate(0, (1-alpha)*8).
															Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180)
	if !active {
		col.PassThrough()
	}
	hovered := false
	col.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			name := "@" + s.v.Author
			b := ui.ButtonBase(c.Key("author")).FocusRing(false).Label(name)
			if b.Hovered() {
				hovered = true
			}
			b.Children(func() {
				t := ui.Text(c, name).FontSize(16).FontWeight(700).TextColor(white).TextShadow(0, 1, 2, ui.RGBA(0, 0, 0, 0.4))
				if b.Hovered() {
					t.Underline()
				}
			})
			if b.Clicked() {
				a.openAuthor(p, s.v.Author, s.v.AuthorID)
			}
			when := ago(s.v.Created, time.Now())
			if s.v.Live != nil {
				when = "直播中"
			}
			ui.Text(c, "· "+when).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.6))
		})
		ui.Text(c, s.v.Desc).FontSize(14).TextColor(ui.RGBA(255, 255, 255, 0.88)).MaxLines(2).TextShadow(0, 1, 2, ui.RGBA(0, 0, 0, 0.4))
		if m := s.v.Mix; m.ID != "" {
			text := "合集 · " + m.Name
			if m.Episode > 0 {
				text += fmt.Sprintf(" · 第%d集", m.Episode)
			}
			if m.Updated > 0 {
				text += fmt.Sprintf("，更新至第%d集", m.Updated)
			}
			b := ui.ButtonBase(c.Key("mix")).AlignSelf(ui.Start).Height(30).PaddingX(12).Gap(6).Radius(8).AlignItems(ui.Center).FocusRing(false).Label("合集："+m.Name).Margin(4, 0, 0, 0)
			bg := ui.RGBA(255, 255, 255, 0.14)
			if b.Hovered() {
				hovered = true
				bg = ui.RGBA(255, 255, 255, 0.22)
			}
			b.Background(bg).Children(func() {
				ui.Icon(c, iconLayers).Size(14, 14).TextColor(white)
				ui.Text(c, text).FontSize(12.5).FontWeight(500).TextColor(white).SingleLine()
			})
			if b.Clicked() {
				a.openMix(p, s.v)
			}
		}
	})
	return hovered
}

// controls is the bar under the video, as Douyin's: play, the time, the
// bullet comments on the left; 连播 and 清屏, the definition, the speed, the
// volume, filling the window and the screen on the right; above it the
// progress, which a press or a drag moves the video to. It fades away during
// playback when idle and reappears on pointer hover/movement.
func (a *app) controls(c *ui.Context, s *slot, at time.Duration, w, alpha float32, active bool) {
	if alpha <= 0.01 && !active {
		return
	}
	live := s.v.Live != nil
	show := barFit(w, live)
	var of time.Duration
	if s.ap != nil {
		of = s.ap.Duration()
	}
	if of <= 0 {
		of = s.v.Duration
	}
	col := ui.Column(c.Key("controls")).Absolute().Left(0).Right(0).Bottom(0).
		Opacity(alpha).Translate(0, (1-alpha)*8).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.5), 180)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		if !live {
			a.progress(c, s, at, of)
		}
		ui.Row(c).Height(44).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
			icon, label := iconPause, "暂停"
			if a.paused {
				icon, label = iconPlay, "播放"
			}
			if iconButton(c.Key("toggle"), icon, 16, white, label).Clicked() {
				a.toggle()
			}
			if live {
				ui.Box(c).Size(7, 7).Radius(4).Background(vid.accent)
				ui.Text(c, "直播中 · "+s.v.Live.Viewers+" 人在看").FontSize(12).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.8))
				if chat := a.liveChat; chat != nil {
					if chip(c.Key("live-danmaku"), "弹幕", !a.dmOff).Clicked() {
						a.dmOff = !a.dmOff
						s.clearDanmaku()
					}
					if show[barDanmakuSet] {
						a.danmakuSettingsButton(c, "live-dm-set", &a.dmSettingsOpen, func() {
							a.qualityOpen, a.speedOpen, a.volumeOpen = false, false, false
						})
					}
					if !a.theater && chip(c.Key("live-chat"), "互动", !chat.hidden && !a.clear).Clicked() {
						chat.hidden = !chat.hidden && !a.clear
						if !chat.hidden {
							a.clear = false
							a.notes, a.dms, a.sheet = nil, nil, nil
						}
					}
				}
			} else {
				shown := at
				if a.dragging {
					shown = time.Duration(float64(of) * float64(a.dragAt))
				}
				ui.Text(c, clock(shown)+" / "+clock(of)).FontSize(12).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.85)).Margin(0, 6, 0, 2).SingleLine()
				if show[barDanmaku] && chip(c.Key("danmaku"), "弹幕", !a.dmOff).Clicked() {
					a.dmOff = !a.dmOff
				}
				if show[barDanmakuSet] {
					a.danmakuSettingsButton(c, "dm-set", &a.dmSettingsOpen, func() {
						a.qualityOpen, a.speedOpen, a.volumeOpen = false, false, false
					})
				}
				if show[barInput] {
					a.danmakuInput(c, s)
				}
			}
			ui.Box(c).Grow(1)
			if !live && show[barNext] {
				if toggleChip(c.Key("next"), "连播", a.autoNext).Clicked() {
					a.autoNext = !a.autoNext
				}
			}
			if show[barClear] && toggleChip(c.Key("clear"), "清屏", a.clear).Clicked() {
				a.clear = !a.clear
			}
			if show[barQuality] && (!live || len(s.v.Qualities) > 0) {
				a.qualityMenu(c, s)
			}
			if !live && show[barSpeed] {
				a.speedMenu(c)
			}
			if !live && show[barLater] {
				on := a.later[s.v.ID]
				b := iconButton(c.Key("later"), onOff(on, iconLaterOn, iconLater), 17, onOff(on, vid.accent, white), onOff(on, "移出稍后再看", "稍后再看"))
				if a.laterBusy[s.v.ID] {
					b.Opacity(0.5)
				} else if b.Clicked() {
					a.toggleLater(s.v)
				}
			}
			if show[barPip] && iconButton(c.Key("pip"), iconPip, 17, onOff(a.pipOn, vid.accent, white), onOff(a.pipOn, "关闭小窗", "小窗")).Clicked() {
				a.setPip(!a.pipOn)
			}
			a.volumeButton(c)
			if iconButton(c.Key("theater"), onOff(a.theater && !a.fullScreen(), iconUnfill, iconFillWindow), 16, white, onOff(a.theater && !a.fullScreen(), "退出网页全屏", "网页全屏")).Clicked() {
				if a.fullScreen() {
					a.win.SetFullScreen(false)
				}
				a.theater = !a.theater || a.fullScreen()
			}
			full := a.fullScreen()
			if iconButton(c.Key("full"), onOff(full, iconShrink, iconExpand), 16, white, onOff(full, "退出全屏", "全屏")).Clicked() {
				a.setFullScreen(!full)
			}
		})
	})
}

// barItem is a control of the bar that gives way when the video is too
// narrow for all of them, in this order, the first kept longest. Play, the
// time, the volume, 网页全屏 and 全屏 always show.
type barItem int

const (
	barSpeed barItem = iota
	barQuality
	barDanmaku
	barClear
	barNext
	barPip
	barLater
	barDanmakuSet
	barInput
	barItems
)

// barWidth is how much of the bar each takes with the gap before it, as laid
// out (measured 2026-11-24, the definition's widest, 1080P).
var barWidth = [barItems]float32{51, 72, 51, 75, 75, 39, 39, 36, 270}

// barFit is which items a bar w wide shows: as many as fit, in barItem's
// order, so that a narrower video, as with the comments open beside it,
// drops the least needed first rather than pushing 全屏 out of sight. A
// live stream's bar has its own few, and none of the rest; before the bar
// is laid out (w 0) all show.
func barFit(w float32, live bool) (show [barItems]bool) {
	base := float32(20 + 32 + 88 + 33 + 32 + 32 + 4*6 + 24) // padding, play, time, volume, the two fills, gaps, the least room between
	if live {
		base = 20 + 32 + 180 + 51 + 51 + 33 + 32 + 32 + 6*6 + 24 // play, the live line, its 弹幕 and 互动
	}
	room := w - base
	for it := range barItems {
		if live && it != barQuality && it != barClear && it != barPip && it != barDanmakuSet {
			continue
		}
		if w > 0 && room < barWidth[it] {
			break
		}
		room -= barWidth[it]
		show[it] = true
	}
	return show
}

// danmakuInput is where a bullet comment is written, as Douyin's: Enter or
// 发送 posts it where the video plays, for everyone watching to see.
func (a *app) danmakuInput(c *ui.Context, s *slot) {
	field := ui.Row(c.Key("dm-bar")).Width(260).Height(30).Radius(8).PaddingStart(10).Gap(4).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.12)).Margin(0, 0, 0, 4)
	field.Children(func() {
		in := ui.TextInputBase(c.Key("dm-input"), &a.dmText).Bind(&a.dmBox).Grow(1).Placeholder("发一条友好的弹幕吧").PlaceholderColor(vid.faint).TextColor(vid.text).FontSize(12.5).Label("弹幕内容")
		if in.Submitted() {
			a.sendBullet(s)
		}
		b := ui.ButtonBase(c.Key("dm-send")).Height(30).PaddingX(12).Radius(0, 8, 8, 0).Center().FocusRing(false).Label("发送弹幕")
		ready := strings.TrimSpace(a.dmText) != ""
		b.Background(onOff(ready, vid.accent, ui.RGBA(255, 255, 255, 0.08))).Children(func() {
			ui.Text(c, "发送").FontSize(12.5).FontWeight(600).TextColor(onOff(ready, white, ui.RGBA(255, 255, 255, 0.5)))
		})
		if b.Clicked() {
			a.sendBullet(s)
		}
	})
}

// pipView is 小窗: the current video alone, which drags the window; under
// the pointer a play button and a close one. Escape closes it.
func (a *app) pipView(c *ui.Context) {
	a.lastViewAt = a.now()
	c.OnShortcut(0, ui.KeyEscape, func() { a.setPip(false); a.redraw() })
	c.OnShortcut(0, ui.KeySpace, func() { a.toggle(); a.redraw() })
	t := *ui.DarkTheme()
	t.Background = ui.Color{}
	t.Font = appFont
	c.SetTheme(&t)
	a.syncAwake() // paused here while the main window builds no frame
	a.pipVideo.begin(a.pip)
	defer a.pipVideo.end()
	box := ui.Box(c).Fill().DragWindow()
	box.Children(func() {
		a.pipVideo.background(c, ui.RGB(0, 0, 0))
		var s *slot
		if p := a.cur(); p.plays() && p.idx < len(p.list) {
			s = p.list[p.idx]
		}
		if s == nil || s.vp == nil {
			box.Center().Children(func() {
				ui.Text(c, "在主窗口里选一个视频播放").FontSize(13).TextColor(vid.muted)
			})
			return
		}
		a.pipVideo.video(c, s.vp, false, ui.Element{}, 0).Fill().Fit(ui.Contain)
		if box.Hovered() || a.paused {
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Height(40).PaddingX(8).Gap(4).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.6), 180).Children(func() {
				if iconButton(c.Key("pip-toggle"), onOff(a.paused, iconPlay, iconPause), 16, white, onOff(a.paused, "播放", "暂停")).Clicked() {
					a.toggle()
					a.redraw()
				}
				ui.Text(c, "@"+s.v.Author).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if iconButton(c.Key("pip-close"), iconClose, 15, white, "关闭小窗").Clicked() {
					a.setPip(false)
					a.redraw()
				}
			})
		}
	})
}

// redraw has both windows build again, after a change in the other one.
func (a *app) redraw() {
	if a.win != nil {
		a.win.Invalidate()
	}
	if a.pip != nil {
		a.pip.Invalidate()
	}
}

// fullScreen tells whether the window fills the screen.
func (a *app) fullScreen() bool { return a.win != nil && a.win.IsFullScreen() }

// setFullScreen has the video fill the screen, or not: the window full
// screen, and the video filling it.
func (a *app) setFullScreen(on bool) {
	if a.win != nil {
		a.win.SetFullScreen(on)
	}
	a.theater = on
}

// progressFPS is how often the bar's fill moves on as the video plays: a few
// px a second, smooth at it.
const progressFPS = 30

// progress is the line of how far the video played, over the bar, as
// Douyin's: inset as the bar's buttons are, thicker under the pointer with a
// knob, the stretch up to the pointer lighter and the time there above it.
// A press or a drag moves the video there, at its release.
func (a *app) progress(c *ui.Context, s *slot, at, of time.Duration) {
	bar := ui.Box(c.Key("progress")).Height(18).Margin(0, 12).Cursor(ui.CursorPointer).Label("进度")
	w := bar.Bounds().W
	frac := func(x float32) float32 {
		if w <= 0 {
			return 0
		}
		return max(0, min(1, x/w))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && of > 0 && (s.dec != nil || s.live != nil && s.v.Live == nil):
			a.dragging, a.dragAt = true, frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerMove && a.dragging:
			a.dragAt = frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerUp && a.dragging:
			a.dragging = false
			if !ev.Canceled {
				a.seek(s, time.Duration(float64(of)*float64(frac(ev.X))))
			}
			return true
		}
		return false
	})
	f := float32(0)
	if of > 0 {
		f = min(1, float32(at)/float32(of))
	}
	if a.dragging {
		f = a.dragAt
	}
	// Asked for as it is built, the pointer brings a frame each time it moves
	// over the bar: the time above it follows it, not the clock's redraws.
	px, _, over := bar.PointerPosition()
	hot := over || a.dragging
	pointer := frac(px)
	if a.dragging {
		pointer = a.dragAt
	}
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		f := f
		if s.vp != nil && !a.dragging && of > 0 { // the clock as it paints, gliding without building the view
			f = min(1, float32(s.at())/float32(of))
			if !a.paused {
				p.AnimationFrameRate(progressFPS)
			}
		}
		h := float32(3)
		if hot {
			h = 5
		}
		y := r.Y + r.H/2 - h/2
		// A faint dark edge keeps the line seen over a bright picture.
		p.Fill(ui.Rect{X: r.X - 1, Y: y - 1, W: r.W + 2, H: h + 2}, ui.RGBA(0, 0, 0, 0.25), h/2+1)
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
		if hot && !a.dragging && pointer > f {
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * pointer, H: h}, ui.RGBA(255, 255, 255, 0.5), h/2)
		}
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * f, H: h}, white, h/2)
		if hot {
			const k = 13
			p.Fill(ui.Rect{X: r.X + r.W*f - k/2, Y: y + h/2 - k/2, W: k, H: k}, white, k/2)
		}
	})
	if hot && of > 0 && w > 0 {
		bar.Children(func() {
			const tipW = 56
			x := max(0, min(w-tipW, w*pointer-tipW/2))
			ui.Box(c.Key("tip")).Absolute().Bottom(20).Left(x).Width(tipW).Height(22).Radius(6).Center().
				Background(ui.RGBA(0, 0, 0, 0.72)).PassThrough().Children(func() {
				ui.Text(c, clock(time.Duration(float64(of)*float64(pointer)))).FontSize(11.5).FontWeight(600).TextColor(white)
			})
		})
	}
}

// toggleChip is a switch of the bar with its name, as Douyin's 连播 and 清屏.
func toggleChip(c *ui.Context, label string, on bool) ui.Element {
	b := ui.ButtonBase(c).Height(28).PaddingX(6).Gap(6).Radius(8).AlignItems(ui.Center).FocusRing(false).Label(label).Role(ui.RoleSwitch).Checked(on)
	if b.Hovered() {
		b.Background(ui.RGBA(255, 255, 255, 0.1))
	}
	return b.Children(func() {
		ui.Box(c).Width(26).Height(15).Radius(8).Background(onOff(on, vid.accent, ui.RGBA(255, 255, 255, 0.3))).Children(func() {
			ui.Box(c).Absolute().Top(2).Left(onOff[float32](on, 13, 2)).Size(11, 11).Radius(6).Background(white)
		})
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(onOff(on, white, ui.RGBA(255, 255, 255, 0.75)))
	})
}

// barMenu is a menu that rises from a chip of the bar.
func barMenu(c *ui.Context, key string, anchor ui.Element, open *bool, width float32, items func()) {
	ui.PopoverBase(c.Key(key), anchor, open, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 8, 0).Padding(5).Gap(1).Width(width).
			Radius(10).Background(ui.Hex("#2b2b2e")).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).Shadow(0, 8, 24, -4, ui.RGBA(0, 0, 0, 0.4)).
			Role(ui.RoleMenu).FocusGroup(ui.Vertical).
			Transition(ui.ElementTransition{Animation: &ui.Snappy, Enter: &ui.Motion{Scale: 0.96, Y: 4}, Exit: &ui.Motion{Scale: 0.98}})
		panel.Children(items)
	})
}

// choice is an item of a bar's menu, marked while chosen.
func choice(c *ui.Context, label string, on bool) ui.Element {
	b := ui.ButtonBase(c.Key(label)).Role(ui.RoleMenuItemRadio).Checked(on).Label(label).Height(30).PaddingX(10).Radius(7).
		AlignItems(ui.Center).Justify(ui.Center).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(vid.press)
	}
	return b.Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, vid.accent, vid.text))
	})
}

// qualityMenu chooses the definition: Douyin's pick (智能), or one the
// video or live room comes in.
func (a *app) qualityMenu(c *ui.Context, s *slot) {
	live := s.v.Live != nil
	cur := a.quality
	if live {
		cur = a.liveQuality
	}
	if cur == "" {
		cur = "智能"
	}
	shown := cur
	if live && cur != "智能" && len(s.v.Qualities) > 0 {
		found := false
		for _, q := range s.v.Qualities {
			if q.Name == cur {
				found = true
				break
			}
		}
		if !found {
			shown = "智能"
		}
	}
	if !live { // what this video plays in, as 1080P with 4K chosen where it has none
		shown = videoQuality(s.v, cur).Name
		if shown == "" {
			shown = "智能"
		}
	}
	b := chip(c.Key("quality"), shown, shown != "智能")
	b.Label("清晰度：" + shown)
	if b.Clicked() {
		a.qualityOpen = !a.qualityOpen
	}
	barMenu(c, "quality-menu", b, &a.qualityOpen, 96, func() {
		names := []string{"智能"}
		for _, q := range s.v.Qualities {
			names = append(names, q.Name)
		}
		for _, n := range names {
			if choice(c, n, n == shown).Clicked() {
				a.qualityOpen = false
				if n != shown || (live && n != cur) {
					if live {
						a.setLiveQuality(n)
					} else {
						a.setQuality(n)
					}
					a.toast = "清晰度：" + n
				}
			}
		}
	})
}

// speedMenu chooses the speed, as Douyin's: 2x down to 0.75x.
func (a *app) speedMenu(c *ui.Context) {
	label := "倍速"
	if a.speed != 0 && a.speed != 1 {
		label = strconv.FormatFloat(a.speed, 'f', -1, 64) + "x"
	}
	b := chip(c.Key("speed"), label, a.speed != 0 && a.speed != 1)
	b.Label("倍速：" + label)
	if b.Clicked() {
		a.speedOpen = !a.speedOpen
	}
	barMenu(c, "speed-menu", b, &a.speedOpen, 84, func() {
		for _, sp := range speeds {
			name := strconv.FormatFloat(sp, 'f', -1, 64) + "x"
			if choice(c, name, sp == a.speed || a.speed == 0 && sp == 1).Clicked() {
				a.speedOpen = false
				a.setSpeed(sp)
			}
		}
	})
}

// volumeButton shows the volume, muted or not; a click opens a slider, with
// a button that mutes and unmutes under it.
func (a *app) volumeButton(c *ui.Context) {
	icon := iconVolume
	if a.muted || a.volume == 0 {
		icon = iconMuted
	}
	b := iconButton(c.Key("volume"), icon, 17, white, "音量")
	if b.Clicked() {
		a.volumeOpen = !a.volumeOpen
	}
	barMenu(c, "volume-menu", b, &a.volumeOpen, 48, func() {
		ui.Text(c, fmt.Sprint(int(math.Round(a.loudness()*100)))).FontSize(12).TextColor(vid.text).AlignSelf(ui.Center).Margin(4, 0)
		const knob, track = 14, 4
		v := a.volume
		if a.muted {
			v = 0
		}
		sl := ui.SliderBase(c.Key("volume-slider"), &v, 0, 1).Vertical().Size(knob+12, 110).PaddingY(knob / 2).Step(0.01).
			AlignSelf(ui.Center).FocusRing(false).Label("音量大小")
		if sl.Changed() {
			a.setVolume(v, false)
		}
		sl.Draw(func(p *ui.Painter, r ui.Rect) {
			top, foot := r.Y+knob/2, r.Y+r.H-knob/2
			x := r.X + (r.W-track)/2
			y := foot - (foot-top)*float32(v)
			p.Fill(ui.Rect{X: x, Y: top - track/2, W: track, H: foot - top + track}, ui.RGBA(255, 255, 255, 0.2), track/2)
			p.Fill(ui.Rect{X: x, Y: y, W: track, H: foot - y + track/2}, vid.accent, track/2)
			p.Fill(ui.Rect{X: r.X + (r.W-knob)/2, Y: y - knob/2, W: knob, H: knob}, white, knob/2)
		})
		m := iconButton(c.Key("mute"), onOff(a.muted, iconMuted, iconVolume), 15, vid.text, onOff(a.muted, "取消静音", "静音")).AlignSelf(ui.Center)
		if m.Clicked() {
			if a.volume == 0 {
				a.volume = 0.5
			}
			a.setVolume(a.volume, !a.muted)
		}
	})
}

// rail is the column down the right of the video, as Douyin's: the author,
// the likes, the comments, the saves, sharing, listening, and more. A like
// or a save shows at once and goes to Douyin through the app's page, a
// moment on (some seconds the first time); the button is dimmed till then. On a short stage the column shrinks
// to fit. It fades with the controls and reports whether the column is hovered.
func (a *app) rail(c *ui.Context, p *page, s *slot, height, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	icon, gap := float32(34), float32(14)
	if height > 0 && height < 680 {
		icon, gap = 28, 8
	}
	shadow := ui.RGBA(0, 0, 0, 0.45)
	col := ui.Column(c.Key("rail")).Absolute().Right(14).Bottom(64).Gap(gap).AlignItems(ui.Center).Opacity(alpha)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		avatarSize := icon + 16
		canFollow := s.v.AuthorID != "" && s.v.AuthorID != a.me.ID
		ui.Box(c.Key("author-wrap")).Size(avatarSize, avatarSize+onOff(canFollow, float32(10), float32(0))).Margin(0, 0, 2, 0).Children(func() {
			ab := ui.ButtonBase(c.Key("avatar")).Absolute().Top(0).Left(0).FocusRing(false).Label("作者主页").
				Radius(999).Border(2, white)
			ab.Children(func() { a.avatar(c, vid, s.v.Avatar, s.v.Author, avatarSize) })
			if ab.Clicked() {
				a.openAuthor(p, s.v.Author, s.v.AuthorID)
			}
			if canFollow {
				status := a.followStatus(s.v.AuthorID, s.v.AuthorFollow)
				busy := a.followBusy[s.v.AuthorID]
				followed := status > 0
				const badge = float32(22)
				fb := ui.ButtonBase(c.Key("follow:" + s.v.AuthorID)).Absolute().
					Left((avatarSize - badge) / 2).Bottom(0).Size(badge, badge).Radius(badge / 2).
					Center().FocusRing(false).Label(onOff(followed, "取消关注作者", "关注作者"))
				if followed {
					fb.Background(ui.RGBA(34, 38, 48, 0.94)).Border(1.5, ui.RGBA(255, 255, 255, 0.75)).Children(func() {
						ui.Icon(c, iconCheck).Size(12, 12).TextColor(white)
					})
				} else {
					fb.Background(vid.accent).Border(1.5, white).Children(func() {
						ui.Icon(c, iconPlus).Size(12, 12).TextColor(white)
					})
				}
				if busy {
					fb.Opacity(0.55)
				} else if fb.Clicked() {
					a.toggleFollow(s.v.AuthorID, s.v.AuthorUID, s.v.Author, s.v.AuthorFollow)
				}
			}
		})
		under := func(text string) {
			ui.Text(c, text).FontSize(14).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.9)).TextShadow(0, 1, 3, shadow).SingleLine()
		}
		// action is a button of the rail: its icon in a circle, and its count
		// under it, which a press on takes too, as Douyin's.
		action := func(key string, ic *ui.SVG, label, text string, color ui.Color) ui.Element {
			b := ui.ButtonBase(c.Key(key)).Column().Gap(2).AlignItems(ui.Center).Label(label).TextColor(color).FocusRing(false)
			bg := ui.Transparent
			if b.Hovered() {
				bg = ui.RGBA(128, 128, 128, 0.2)
			}
			bg = b.AnimateColor("bg", bg, ui.Animation{Duration: 120 * time.Millisecond})
			return b.Children(func() {
				ui.Box(c).Size(icon+16, icon+16).Center().Radius(999).Background(bg).Children(func() { pressedIcon(c, b, ic, icon) })
				if text != "" {
					under(text)
				}
			})
		}
		shares := count(s.v.Shares)
		if s.v.Live == nil { // a room has no counts, nor comments the client reads
			if b := action("like", iconHeartFill, onOff(s.v.Liked, "取消点赞", "点赞"), count(s.v.Likes), onOff(s.v.Liked, vid.accent, white)); s.liking {
				b.Opacity(0.55)
			} else if b.Clicked() {
				a.like(s)
			}
			color := white
			if a.sheet != nil {
				color = vid.accent
			}
			if action("comments", iconComment, "评论", count(s.v.Comments), color).Clicked() {
				if a.sheet != nil {
					a.sheet = nil
				} else {
					a.comments(s)
				}
			}
			if b := action("collects", iconStar, onOff(s.v.Saved, "取消收藏", "收藏"), count(s.v.Collects), onOff(s.v.Saved, starColor, white)); s.saving {
				b.Opacity(0.55)
			} else if b.Clicked() {
				a.collect(s)
			}
		} else {
			shares = "分享"
		}
		if s.v.Live != nil { // a room's link is all there is to share
			if action("share", iconShare, "分享：复制链接", shares, white).Clicked() {
				a.copyLink(s.v)
			}
		} else {
			share := action("share", iconShare, "分享", shares, onOff(a.shareOpen, vid.accent, white))
			if share.Clicked() {
				a.shareOpen, a.shareQuery = !a.shareOpen, ""
			}
			a.sharePanel(c, share, s)
		}
		color := white
		if a.listen {
			color = vid.accent
		}
		if action("listen", iconHeadphones, "听抖音", "听抖音", color).Clicked() {
			a.listen = !a.listen
		}
		more := action("more", iconMore, "更多", "", white)
		if more.Clicked() {
			a.moreOpen = !a.moreOpen
		}
		a.moreMenu(c, more, s)
	})
	return col.Hovered()
}

// sharePanel opens beside the rail's 分享, as Douyin's: a search, the
// accounts followed, each with a button that sends them the video in a
// direct message (through the app's page, some seconds on), and below, copying
// its link, saving it, and opening it on the web.
func (a *app) sharePanel(c *ui.Context, anchor ui.Element, s *slot) {
	ui.PopoverBase(c.Key("share-panel"), anchor, &a.shareOpen, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorStart, ui.AnchorEnd).Margin(0, 10, 0, 0).Width(340).Height(440).Padding(12, 0, 0, 0).
			Radius(14).Background(ui.Hex("#252632")).Border(0.5, ui.RGBA(255, 255, 255, 0.12)).Shadow(0, 10, 30, -6, ui.RGBA(0, 0, 0, 0.5)).
			Role(ui.RoleDialog).Label("分享").
			Transition(ui.ElementTransition{Animation: &ui.Snappy, Enter: &ui.Motion{Scale: 0.96}, Exit: &ui.Motion{Scale: 0.98}})
		panel.Children(func() {
			ui.Row(c).Height(38).Margin(0, 12, 8, 12).PaddingX(12).Gap(8).Radius(10).AlignItems(ui.Center).Background(vid.hover).Children(func() {
				ui.Icon(c, iconSearch).Size(15, 15).TextColor(vid.faint)
				ui.TextInputBase(c.Key("share-search"), &a.shareQuery).Bind(&a.shareBox).Grow(1).Placeholder("搜索").PlaceholderColor(vid.faint).TextColor(vid.text).FontSize(13.5).Label("搜索朋友")
			})
			ui.Text(c, "分享给朋友").FontSize(12).TextColor(vid.faint).Margin(4, 16, 6, 16)
			ui.Scroll(c.Key("share-list")).Grow(1).Children(func() {
				q := strings.ToLower(strings.TrimSpace(a.shareQuery))
				shown := 0
				for _, u := range a.follows {
					if q != "" && !strings.Contains(strings.ToLower(u.Name), q) {
						continue
					}
					shown++
					state := a.shared[s.v.ID+"|"+u.ID]
					ui.Row(c.Key("to:" + u.ID)).Height(56).PaddingX(16).Gap(12).AlignItems(ui.Center).Children(func() {
						a.avatar(c, vid, u.Avatar, u.Name, 40)
						ui.Text(c, u.Name).FontSize(14).TextColor(vid.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						label := map[string]string{"": "分享", "sending": "发送中…", "done": "已分享"}[state]
						b := ui.ButtonBase(c.Key("send")).Height(32).Width(72).Radius(8).Center().FocusRing(false).Label("分享给" + u.Name)
						bg := vid.accent
						switch {
						case state != "":
							bg = vid.press
						case b.Hovered():
							bg = ui.Hex("#ff4d6d")
						}
						b.Background(bg).Children(func() {
							ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(white)
						})
						if state != "" {
							b.Disabled(true)
						} else if b.Clicked() {
							a.shareTo(s.v, u)
						}
					})
				}
				if shown == 0 {
					text := "没有搜索到朋友"
					if len(a.follows) == 0 {
						text = "还没有关注的人"
					}
					ui.Text(c, text).FontSize(12.5).TextColor(vid.faint).Margin(16, 16)
				}
			})
			ui.Row(c).Padding(10, 12, 12, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0.5, 0, 0, 0).BorderColor(vid.hairline).Children(func() {
				link := ui.ButtonBase(c.Key("copy")).Grow(1).Height(38).Radius(10).Gap(6).Center().FocusRing(false).Label("复制链接")
				link.Background(onOff(link.Hovered(), vid.press, vid.hover)).Children(func() {
					ui.Icon(c, iconLink).Size(15, 15).TextColor(vid.text)
					ui.Text(c, "复制链接").FontSize(13.5).TextColor(vid.text)
				})
				if link.Clicked() {
					a.shareOpen = false
					a.copyLink(s.v)
				}
				square := func(key string, ic *ui.SVG, label string) ui.Element {
					b := ui.ButtonBase(c.Key(key)).Size(38, 38).Radius(10).Center().FocusRing(false).Label(label)
					return b.Background(onOff(b.Hovered(), vid.press, vid.hover)).Children(func() {
						ui.Icon(c, ic).Size(16, 16).TextColor(vid.text)
					})
				}
				if b := square("download", iconDownload, "下载"); s.vp == nil || s.saved == "保存中…" {
					b.Disabled(true).Opacity(0.4)
				} else if b.Clicked() {
					a.shareOpen = false
					a.save(s)
				}
				if square("web", iconGlobe, "在浏览器中打开").Clicked() {
					a.shareOpen = false
					if err := mygo.Shell.OpenExternal(videoURL(s.v)); err != nil {
						a.toast = "打不开浏览器：" + err.Error()
					}
				}
			})
		})
	})
}

// moreMenu drops from the rail's 更多: saving the video to Downloads,
// copying its link, and opening it on the web.
func (a *app) moreMenu(c *ui.Context, anchor ui.Element, s *slot) {
	ui.PopoverBase(c.Key("more-menu"), anchor, &a.moreOpen, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorStart, ui.AnchorEnd).Margin(0, 8, 0, 0).Padding(5).Gap(1).Width(200).
			Radius(12).Background(ui.Hex("#2b2b2e")).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).Shadow(0, 8, 24, -4, ui.RGBA(0, 0, 0, 0.35)).
			Role(ui.RoleMenu).FocusGroup(ui.Vertical).Label("更多").
			Transition(ui.ElementTransition{Animation: &ui.Snappy, Enter: &ui.Motion{Scale: 0.96}, Exit: &ui.Motion{Scale: 0.98}})
		label, ic := "下载到「下载」文件夹", iconDownload
		if s.v.Live != nil { // a stream has no file to keep
			label = ""
		}
		switch {
		case s.saved == "保存中…":
			label = "保存中…"
		case strings.HasPrefix(s.saved, "已存到"):
			label, ic = "已下载", iconCheck
		}
		if label != "" {
			if b := menuItem(c, ic, label); s.vp == nil || s.saved == "保存中…" {
				b.Disabled(true).Opacity(0.4)
			} else if b.Clicked() {
				a.moreOpen = false
				a.save(s)
			}
		}
		if menuItem(c, iconLink, "复制链接").Clicked() {
			a.moreOpen = false
			a.copyLink(s.v)
		}
		if menuItem(c, iconGlobe, "在浏览器中打开").Clicked() {
			a.moreOpen = false
			if err := mygo.Shell.OpenExternal(videoURL(s.v)); err != nil {
				a.toast = "打不开浏览器：" + err.Error()
			}
		}
	})
}

// menuItem is an item of a dropdown: an icon and its label, MySpotify's.
func menuItem(c *ui.Context, ic *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c.Key(label)).Role(ui.RoleMenuItem).Label(label).Height(32).PaddingX(9).Gap(9).Radius(7).
		AlignItems(ui.Center).Justify(ui.Start).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(vid.press)
	}
	return b.Children(func() {
		ui.Icon(c, ic).Size(15, 15).TextColor(vid.muted)
		ui.Text(c, label).FontSize(13).TextColor(vid.text)
	})
}

func liveRoomURL(webRID string) string { return "https://live.douyin.com/" + webRID }

// videoURL is a video's page on the web.
func videoURL(v dy.Video) string {
	if v.Live != nil {
		return liveRoomURL(v.Live.WebRID)
	}
	return "https://www.douyin.com/video/" + v.ID
}

// copyLink puts v's link on the clipboard, as Douyin's share does with no app
// to share to.
func (a *app) copyLink(v dy.Video) {
	if err := copyText(videoURL(v)); err != nil {
		a.toast = "复制失败：" + err.Error()
		return
	}
	a.toast = "已复制视频链接"
}

// copyText writes text to the clipboard; a test puts its own.
var copyText = func(text string) error { return mygo.Clipboard.Write(transfer.TextData(text)) }

// commentPanel is the comments of the video beside it, loaded a page at a time.
func (a *app) commentPanel(c *ui.Context, sh *sheet) {
	ui.Column(c.Key("comments")).Width(360).Radius(12).Clip().Background(pal.raised).Children(func() {
		ui.Row(c).Padding(10, 8, 6, 16).Gap(18).AlignItems(ui.Center).Children(func() {
			tab := func(label string, on bool) bool {
				b := ui.ButtonBase(c.Key(label)).Column().Gap(4).AlignItems(ui.Center).FocusRing(false).Label(label)
				b.Children(func() {
					color, weight := pal.muted, 500
					if on {
						color, weight = pal.strong, 700
					}
					ui.Text(c, label).FontSize(14).FontWeight(weight).TextColor(color)
					bar := ui.Box(c).Width(14).Height(2).Radius(1)
					if on {
						bar.Background(pal.accent)
					}
				})
				return b.Clicked()
			}
			if tab("评论 "+count(sh.total), !sh.related) {
				sh.related = false
			}
			if tab("相关推荐", sh.related) {
				sh.related = true
				sh.draft.emojiOpen = false
				if len(sh.rel) == 0 {
					a.moreRelated()
				}
			}
			ui.Box(c).Grow(1)
			if iconButton(c.Key("close"), iconClose, 16, pal.muted, "关闭评论").Clicked() {
				a.sheet = nil
			}
		})
		if sh.related {
			ui.Column(c).Grow(1).MinHeight(0).Children(func() {
				listFoot(c)
				a.relatedList(c, sh)
			})
			return
		}
		sh.rows = sh.rows[:0]
		for i, cm := range sh.items {
			sh.rows = append(sh.rows, commentRow{kind: rowComment, ci: i})
			if cm.Replies > 0 {
				if th := sh.threads[cm.ID]; th != nil && th.open {
					for j := range th.items {
						sh.rows = append(sh.rows, commentRow{kind: rowReply, ci: i, ri: j})
					}
				}
				sh.rows = append(sh.rows, commentRow{kind: rowReplyActions, ci: i})
			}
		}
		sh.rows = append(sh.rows, commentRow{kind: rowFooter})
		sh.list.KeepOffset = true
		if sh.list.Key == nil {
			sh.list.Key = func(i int) any {
				r := sh.rows[i]
				switch r.kind {
				case rowComment:
					if id := sh.items[r.ci].ID; id != "" {
						return "c:" + id
					}
					return r.ci
				case rowReply:
					cm := sh.items[r.ci]
					th := sh.threads[cm.ID]
					if id := th.items[r.ri].ID; id != "" {
						return "r:" + id
					}
					return fmt.Sprintf("r:%d:%d", r.ci, r.ri)
				case rowReplyActions:
					if id := sh.items[r.ci].ID; id != "" {
						return "a:" + id
					}
					return fmt.Sprintf("a:%d", r.ci)
				default:
					return "foot"
				}
			}
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			listFoot(c)
			ui.List(c.Key("comment-list"), &sh.list, len(sh.rows), func(i int) {
				r := sh.rows[i]
				switch r.kind {
				case rowComment:
					cm := sh.items[r.ci]
					padBottom := float32(10)
					if cm.Replies > 0 {
						padBottom = 2
					}
					ui.Row(c).Padding(10, 16, padBottom, 16).Gap(10).AlignItems(ui.Start).Children(func() {
						a.commentAvatar(c, cm, 30)
						ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							a.commentText(c, sh, cm, 14, false, cm.ID)
						})
					})
				case rowReply:
					cm := sh.items[r.ci]
					th := sh.threads[cm.ID]
					rep := th.items[r.ri]
					ui.Row(c).Padding(6, 16, 0, 56).Gap(8).AlignItems(ui.Start).Children(func() {
						a.commentAvatar(c, rep, 22)
						ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							a.commentText(c, sh, rep, 13, true, cm.ID)
						})
					})
				case rowReplyActions:
					cm := sh.items[r.ci]
					ui.Column(c).Padding(2, 16, 10, 56).Gap(2).Children(func() {
						a.replyThreadActions(c, sh, cm)
					})
				case rowFooter:
					ui.Row(c.Key("comment-foot")).Padding(12, 16, 12+listFade, 16).Justify(ui.Center).Children(func() {
						switch {
						case sh.fetching:
							ui.Text(c, "载入中…").FontSize(12).TextColor(pal.faint)
						case sh.msg != "":
							ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, sh.msg).FontSize(12).TextColor(pal.faint)
								if !sh.done {
									if ui.Button(c.Key("retry"), "重试").Clicked() {
										a.moreComments(sh)
									}
								}
							})
						case !sh.done:
							if ui.Button(c.Key("more"), "更多评论").Clicked() {
								a.moreComments(sh)
							}
						case len(sh.items) == 0:
							ui.Text(c, "还没有评论").FontSize(12).TextColor(pal.faint)
						}
					})
				}
			}).Grow(1)
		})
		a.commentComposer(c, sh)
	})
}

func (a *app) commentAvatar(c *ui.Context, cm dy.Comment, size float32) {
	if cm.AuthorID == "" {
		a.avatar(c, pal, cm.Avatar, cm.Author, size)
		return
	}
	b := ui.ButtonBase(c.Key("avatar:" + cm.ID)).Size(size, size).Radius(size / 2).Clip().FocusRing(false).
		Cursor(ui.CursorPointer).Label("查看 " + cm.Author + " 主页")
	b.Children(func() {
		a.avatar(c, pal, cm.Avatar, cm.Author, size)
	})
	if b.Clicked() {
		a.openAuthor(a.cur(), cm.Author, cm.AuthorID)
	}
}

// commentText is a comment's author (and whom a reply answers), its text,
// and when and where from, in its text size, beside its reply and like buttons.
func (a *app) commentText(c *ui.Context, sh *sheet, cm dy.Comment, size float32, reply bool, rootID string) {
	nameSize := size - 2
	nameBtn := func(key, name, id string) {
		if id == "" {
			ui.Text(c, name).FontSize(nameSize).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
			return
		}
		b := ui.ButtonBase(c.Key(key)).Radius(4).FocusRing(false).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0).Label(name)
		b.Children(func() {
			t := ui.Text(c, name).FontSize(nameSize).TextColor(onOff(b.Hovered(), pal.strong, pal.muted)).SingleLine()
			if b.Hovered() {
				t.Underline()
			}
		})
		if b.Clicked() {
			a.openAuthor(a.cur(), name, id)
		}
	}
	if cm.AuthorID == "" && cm.ReplyToID == "" {
		who := cm.Author
		if cm.ReplyTo != "" {
			who += " ▸ " + cm.ReplyTo
		}
		ui.Text(c, who).FontSize(nameSize).TextColor(pal.muted).SingleLine()
	} else {
		ui.Row(c.Key("who")).Gap(4).AlignItems(ui.Center).Children(func() {
			nameBtn("author:"+cm.ID, cm.Author, cm.AuthorID)
			if cm.ReplyTo != "" {
				ui.Text(c, "▸").FontSize(nameSize).TextColor(pal.faint)
				nameBtn("replyto:"+cm.ID, cm.ReplyTo, cm.ReplyToID)
			}
		})
	}
	a.commentBody(c, sh, cm, size)
	meta := ago(cm.Time, time.Now())
	if cm.Place != "" {
		meta += " · " + cm.Place
	}
	ui.Row(c.Key("meta")).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, meta).FontSize(11).TextColor(pal.faint).Grow(1).SingleLine()
		if rootID != "" {
			rb := ui.ButtonBase(c.Key("reply:" + cm.ID)).PaddingX(6).Height(24).Radius(6).Center().FocusRing(false).Label("回复")
			rb.Children(func() {
				ui.Text(c, "回复").FontSize(11).TextColor(onOff(rb.Hovered(), pal.text, pal.faint))
			})
			if rb.Clicked() {
				replyID := ""
				if reply {
					replyID = cm.ID
				}
				a.setReplyTarget(sh, rootID, replyID, cm.Author)
			}
		}
		b := ui.ButtonBase(c.Key("like:" + cm.ID)).Row().Gap(4).PaddingX(6).Height(24).Radius(6).AlignItems(ui.Center).FocusRing(false).
			Label(onOff(cm.Liked, "取消赞评论", "赞评论"))
		color := onOff(cm.Liked, pal.accent, onOff(b.Hovered(), pal.text, pal.faint))
		b.Children(func() {
			ui.Icon(c, onOff(cm.Liked, iconHeartFill, iconHeart)).Size(13, 13).TextColor(color)
			ui.Text(c, count(cm.Likes)).FontSize(11).TextColor(color)
		})
		if sh.liking[cm.ID] {
			b.Opacity(0.5)
		} else if b.Clicked() {
			a.toggleCommentLike(sh, cm.ID, reply)
		}
	})
}

// emojiName finds what may name an emoji in a comment, as [捂脸].
var emojiName = regexp.MustCompile(`\[[^\[\]]{1,8}\]`)

// emojiPics are the pictures of a text's emoji, by the rune of their object.
type emojiPics map[int]*ui.Bitmap

func (e emojiPics) draw(p *ui.Painter, at int, r ui.Rect) { p.Image(e[at], r, ui.Contain) }

type emojiKey struct {
	text   string
	size   float32
	weight int
}

type emojiRef struct {
	runePos int
	url     string
}

type emojiCached struct {
	spans []ui.Span
	refs  []emojiRef
	dm    *dmShaped // the text shaped as a bullet comment, once one shows it (danmakuText)
}

// emojiSpans are text in size and weight, the emoji it names objects in it,
// as Douyin draws them, whose pictures pics draws (Element.DrawObjects). A
// name not among a.emoji stays text; a.emoji loads once first asked for.
func (a *app) emojiSpans(text string, size float32, weight int) ([]ui.Span, emojiPics) {
	a.ensureEmojis()
	key := emojiKey{text: text, size: size, weight: weight}
	entry, ok := a.emojiCache[key]
	if !ok {
		var spans []ui.Span
		var refs []emojiRef
		if len(a.emoji) > 0 && strings.ContainsRune(text, '[') {
			runes, last := 0, 0
			for _, m := range emojiName.FindAllStringIndex(text, -1) {
				u := a.emoji[text[m[0]:m[1]]]
				if u == "" {
					continue
				}
				before := text[last:m[0]]
				spans = append(spans, ui.Span{Text: before, Size: size, Weight: weight},
					ui.Span{Text: "\uFFFC", ObjectWidth: size * 1.3, ObjectHeight: size * 1.1, ObjectDescent: size * 0.2})
				runes += utf8.RuneCountInString(before)
				refs = append(refs, emojiRef{runePos: runes, url: u})
				runes++
				last = m[1]
			}
			spans = append(spans, ui.Span{Text: text[last:], Size: size, Weight: weight})
		} else {
			spans = []ui.Span{{Text: text, Size: size, Weight: weight}}
		}
		entry = emojiCached{spans: spans, refs: refs}
		if a.emojiCache == nil || len(a.emojiCache) >= 512 {
			a.emojiCache = map[emojiKey]emojiCached{}
		}
		a.emojiCache[key] = entry
	}
	if len(entry.refs) == 0 {
		return entry.spans, nil
	}
	pics := make(emojiPics, len(entry.refs))
	for _, ref := range entry.refs {
		pics[ref.runePos] = a.img.getSized(ref.url, emojiEdge)
	}
	return entry.spans, pics
}

// commentBody is a comment's text, with the emoji it names drawn in it, as
// Douyin's, then its pictures.
func (a *app) commentBody(c *ui.Context, sh *sheet, cm dy.Comment, size float32) {
	if len(cm.Links) != 0 {
		a.commentRichText(c, sh, cm, size)
	} else if cm.Text != "" {
		spans, pics := a.emojiSpans(cm.Text, size, 0)
		if len(pics) == 0 {
			ui.Text(c, cm.Text).FontSize(size).TextColor(pal.text)
		} else {
			ui.RichText(c, spans...).FontSize(size).TextColor(pal.text).Label(cm.Text).DrawObjects(pics.draw)
		}
	}
	for i, pic := range cm.Pics {
		const edge = 120
		bmp := a.img.getSized(pic.Thumb, commentPicEdge)
		w, h := float32(edge), float32(edge)
		if bmp != nil {
			bw, bh := bmp.Size()
			s := edge / float32(max(bw, bh))
			w, h = float32(bw)*s, float32(bh)*s
		}
		b := ui.ButtonBase(c.Key(fmt.Sprint("pic", i))).Size(w, h).Radius(8).Clip().Background(pal.hover).Margin(2, 0, 0, 0).FocusRing(false).Label("查看评论图片")
		b.Children(func() {
			if bmp != nil {
				ui.Image(c, bmp).Size(w, h)
			}
		})
		if b.Clicked() {
			a.openPicViewer(cm.Pics, i)
		}
	}
}

// replyThreadActions renders the reply thread status and 展开 / 展开更多 / 收起 controls.
func (a *app) replyThreadActions(c *ui.Context, sh *sheet, cm dy.Comment) {
	th := sh.threads[cm.ID]
	open := th != nil && th.open
	if open && th.msg != "" {
		ui.Text(c, th.msg).FontSize(11.5).TextColor(pal.faint)
	}
	link := func(key, label string) bool {
		b := ui.ButtonBase(c.Key(key)).Padding(4, 6).Margin(0, 0, 0, -6).Radius(6).FocusRing(false).Label(label)
		b.Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(onOff(b.Hovered(), pal.text, pal.muted))
		})
		return b.Clicked()
	}
	ui.Row(c.Key("reply-actions")).Gap(16).AlignItems(ui.Center).Children(func() {
		switch {
		case !open:
			if link("open", fmt.Sprintf("展开 %d 条回复", cm.Replies)) {
				a.toggleReplies(cm)
			}
			return
		case th.fetching:
			ui.Text(c, "载入中…").FontSize(11.5).TextColor(pal.faint)
			return
		case !th.done && len(th.items) < cm.Replies:
			label := "展开更多"
			if th.msg != "" {
				label = "重试"
			}
			if link("more", label) {
				a.moreReplies(th)
			}
		}
		if link("close", "收起") {
			a.toggleReplies(cm)
		}
	})
}

// relatedList is the 相关推荐 tab: the videos Douyin relates to the one
// playing, each a cover beside its text, which plays it.
func (a *app) relatedList(c *ui.Context, sh *sheet) {
	ui.Scroll(c.Key("related-list")).Grow(1).Padding(4, 12, listFade, 12).Gap(6).Children(func() {
		for i, v := range sh.rel {
			b := ui.ButtonBase(c.Key(fmt.Sprint(i))).Row().Padding(6).Gap(10).Radius(10).AlignItems(ui.Start).Justify(ui.Start).FocusRing(false).Label(v.Desc)
			if b.Hovered() {
				b.Background(pal.hover)
				a.img.get(v.Poster) // what the stage shows until the video does
			}
			b.Children(func() {
				ui.Box(c).Width(112).AspectRatio(4.0 / 3).Radius(8).Clip().Background(pal.press).Children(func() {
					if bmp := a.img.getSized(v.Cover, thumbEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					}
					ui.Text(c, clock(v.Duration)).Absolute().Right(5).Bottom(4).FontSize(10.5).FontWeight(600).TextColor(white).TextShadow(0, 1, 2, ui.RGBA(0, 0, 0, 0.6))
				})
				ui.Column(c).Gap(5).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, v.Desc).FontSize(13).TextColor(pal.text).MaxLines(2)
					ui.Text(c, "@"+v.Author+" · ♥ "+count(v.Likes)).FontSize(11.5).TextColor(pal.faint).SingleLine()
				})
			})
			if b.Clicked() {
				a.playRelated(i)
			}
		}
		ui.Row(c).Padding(12, 0).Justify(ui.Center).Children(func() {
			switch {
			case sh.relBusy:
				ui.Text(c, "载入中…").FontSize(12).TextColor(pal.faint)
			case sh.relMsg != "":
				ui.Text(c, sh.relMsg).FontSize(12).TextColor(pal.faint)
			case !sh.relDone && len(sh.rel) > 0:
				if ui.Button(c.Key("more-related"), "更多").Clicked() {
					a.moreRelated()
				}
			case len(sh.rel) == 0:
				ui.Text(c, "没有相关推荐").FontSize(12).TextColor(pal.faint)
			}
		})
	})
}

// byline is a card's author and when the video came out; a live room has
// no date.
func byline(v dy.Video) string {
	if v.Live != nil {
		return "@" + v.Author
	}
	return "@" + v.Author + " · " + ago(v.Created, time.Now())
}

// starColor is a saved video's star, as Douyin's.
var starColor = ui.Hex("#ffb802")

// onOff is yes when on, else no.
func onOff[T any](on bool, yes, no T) T {
	if on {
		return yes
	}
	return no
}

// liveBadge marks a live room's cover, at its top left.
func liveBadge(c *ui.Context) {
	ui.Row(c).Absolute().Top(8).Left(8).Height(20).PaddingX(7).Gap(4).Radius(5).AlignItems(ui.Center).Background(pal.accent).Children(func() {
		ui.Box(c).Size(5, 5).Radius(3).Background(white)
		ui.Text(c, "直播中").FontSize(11).FontWeight(700).TextColor(white)
	})
}

// chip is a small text button of the control bar, bright while on.
func chip(c *ui.Context, label string, on bool) ui.Element {
	b := ui.ButtonBase(c).Height(28).PaddingX(10).Radius(8).Center().FocusRing(false).Label(label)
	if b.Hovered() {
		b.Background(ui.RGBA(255, 255, 255, 0.12))
	}
	color := ui.RGBA(255, 255, 255, 0.55)
	if on {
		color = white
	}
	return b.Children(func() { ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(color) })
}

// notePanel is the notifications beside the page, loaded a page at a time:
// who, what they did, and what it was about.
func (a *app) notePanel(c *ui.Context, n *notes) {
	ui.Column(c.Key("notes")).Width(360).Radius(12).Clip().Background(pal.raised).Children(func() {
		listFoot(c) // under the list, the last flow child
		ui.Row(c).Padding(10, 8, 6, 16).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "通知").FontSize(14).FontWeight(600).TextColor(pal.text).Grow(1)
			if iconButton(c.Key("close"), iconClose, 16, pal.muted, "关闭通知").Clicked() {
				a.notes = nil
			}
		})
		ui.Scroll(c.Key("note-list")).Grow(1).Padding(0, 0, listFade, 0).Children(func() {
			for i, it := range n.items {
				ui.Row(c.Key(fmt.Sprint(i))).Padding(10, 16).Gap(10).AlignItems(ui.Start).Children(func() {
					a.avatar(c, pal, it.User.Avatar, it.User.Name, 34)
					ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							b := ui.ButtonBase(c.Key("who")).FocusRing(false).Label(it.User.Name).Shrink(1).MinWidth(0)
							b.Children(func() {
								t := ui.Text(c, it.User.Name).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
								if b.Hovered() {
									t.Underline()
								}
							})
							if b.Clicked() {
								a.openAuthor(a.cur(), it.User.Name, it.User.ID)
							}
							ui.Text(c, it.Action).FontSize(12.5).TextColor(pal.muted).SingleLine()
						})
						if it.Text != "" {
							ui.Text(c, it.Text).FontSize(13).TextColor(pal.text).MaxLines(2)
						}
						ui.Text(c, ago(it.Time, time.Now())).FontSize(11).TextColor(pal.faint)
					})
				})
			}
			ui.Row(c).Padding(12, 16).Justify(ui.Center).Children(func() {
				switch {
				case n.fetching:
					ui.Text(c, "载入中…").FontSize(12).TextColor(pal.faint)
				case n.msg != "":
					ui.Text(c, n.msg).FontSize(12).TextColor(pal.faint)
				case !n.done:
					if ui.Button(c.Key("more"), "更多通知").Clicked() {
						a.moreNotes()
					}
				case len(n.items) == 0:
					ui.Text(c, "没有通知").FontSize(12).TextColor(pal.faint)
				}
			})
		})
	})
}

// dmPanel is the inbox beside the page: the chats, each its peer and last
// message, and a chat's messages once one is clicked, the user's on the
// right. It only reads: replies are for the Douyin app.
func (a *app) dmPanel(c *ui.Context, d *dms) {
	ui.Column(c.Key("dms")).Width(360).Radius(12).Clip().Background(pal.raised).Children(func() {
		var open *dy.Chat
		if d.open >= 0 && d.open < len(d.chats) {
			open = &d.chats[d.open]
		}
		ui.Row(c).Padding(10, 8, 6, 8).Gap(2).AlignItems(ui.Center).Children(func() {
			title := "私信"
			if open != nil {
				if iconButton(c.Key("inbox"), iconBack, 16, pal.muted, "返回私信列表").Clicked() {
					d.open = -1
				}
				title = open.Peer.Name
			}
			ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(pal.text).Grow(1).SingleLine().Shrink(1).MinWidth(0).Margin(0, 8)
			if iconButton(c.Key("close"), iconClose, 16, pal.muted, "关闭私信").Clicked() {
				a.dms = nil
			}
		})
		ui.Column(c).Grow(1).MinHeight(0).Children(func() { // the list, above the note at the foot
			listFoot(c)
			if open != nil {
				a.chatView(c, open)
			} else {
				ui.Scroll(c.Key("chat-list")).Grow(1).Padding(0, 0, listFade, 0).Children(func() {
					for i, ch := range d.chats {
						b := ui.ButtonBase(c.Key(ch.ID)).Row().Padding(10, 16).Gap(10).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(ch.Peer.Name)
						if b.Hovered() {
							b.Background(pal.hover)
						}
						b.Children(func() {
							a.avatar(c, pal, ch.Peer.Avatar, ch.Peer.Name, 40)
							ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
								var m dy.Message
								if len(ch.Msgs) > 0 {
									m = ch.Msgs[len(ch.Msgs)-1]
								}
								ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, ch.Peer.Name).FontSize(13.5).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).Grow(1)
									ui.Text(c, ago(m.Time, time.Now())).FontSize(11).TextColor(pal.faint)
								})
								ui.Text(c, m.Text).FontSize(12.5).TextColor(pal.muted).SingleLine()
							})
						})
						if b.Clicked() {
							d.open = i
						}
					}
					ui.Row(c).Padding(12, 16).Justify(ui.Center).Children(func() {
						switch {
						case d.loading:
							ui.Text(c, "载入中…").FontSize(12).TextColor(pal.faint)
						case d.msg != "":
							ui.Text(c, d.msg).FontSize(12).TextColor(pal.faint)
						case len(d.chats) == 0:
							ui.Text(c, "没有私信").FontSize(12).TextColor(pal.faint)
						}
					})
				})
			}
		})
		ui.Text(c, "只读，不会标为已读；回复请用抖音 App").FontSize(11).TextColor(pal.faint).Margin(6, 16, 12, 16)
	})
}

// chatView is a chat's messages as bubbles, the user's on the right in the
// accent, the peer's on the left, Douyin's tips small in the middle.
func (a *app) chatView(c *ui.Context, ch *dy.Chat) {
	ui.Scroll(c.Key("chat:"+ch.ID)).Grow(1).Padding(8, 14, listFade, 14).Gap(10).Children(func() {
		for i, m := range ch.Msgs {
			if m.Tip {
				ui.Text(c.Key(fmt.Sprint(i)), m.Text).FontSize(11).TextColor(pal.faint).TextAlign(ui.Center).Margin(4, 16)
				continue
			}
			row := ui.Row(c.Key(fmt.Sprint(i))).Justify(ui.Start)
			bg, ink, when := pal.press, pal.text, pal.faint
			if m.Mine {
				row.Justify(ui.End)
				bg, ink, when = pal.accent, white, ui.RGBA(255, 255, 255, 0.55)
			}
			row.Children(func() {
				ui.Column(c).MaxWidth(250).Padding(8, 12).Radius(12).Background(bg).Gap(3).Children(func() {
					ui.Text(c, m.Text).FontSize(13.5).TextColor(ink).Selectable()
					ui.Text(c, ago(m.Time, time.Now())).FontSize(10).TextColor(when)
				})
			})
		}
	})
}

// iconButton is a borderless round button showing an icon, which a soft
// circle marks under the pointer and which gives a little as it is
// pressed: MySpotify's.
func iconButton(c *ui.Context, icon *ui.SVG, size float32, color ui.Color, label string) ui.Element {
	b := ui.ButtonBase(c).Size(size+16, size+16).Center().Radius(999).Label(label).TextColor(color).FocusRing(false)
	bg := ui.Transparent
	if b.Hovered() {
		bg = ui.RGBA(128, 128, 128, 0.2)
	}
	b.Background(b.AnimateColor("bg", bg, ui.Animation{Duration: 120 * time.Millisecond}))
	return b.Children(func() { pressedIcon(c, b, icon, size) })
}

// pressedIcon is icon in b, shrinking while b is pressed. The icon shrinks,
// not b, whose shrinking took its edge from a press soon after the last
// (2026-11-19: 50 ms after) and, on the rail, would shrink the count with it.
func pressedIcon(c *ui.Context, b ui.Element, icon *ui.SVG, size float32) {
	pose := ui.Pose{}
	if b.Pressed() {
		pose.Scale = 0.88
	}
	ui.Icon(c, icon).Size(size, size).AnimatePose(pose, ui.Snappy)
}

// ago is when something was posted, as Douyin says it: minutes, hours or
// days ago within a week, then the day, with the year if not this one.
func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero() || t.Unix() <= 0:
		return ""
	case d < time.Hour:
		return fmt.Sprintf("%d分钟前", max(1, int(d.Minutes())))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d小时前", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d天前", int(d.Hours()/24))
	case t.Year() == now.Year():
		return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
	default:
		return fmt.Sprintf("%d年%d月%d日", t.Year(), t.Month(), t.Day())
	}
}

// clock is a length as 07:24, or 1:02:03 past an hour.
func clock(d time.Duration) string {
	s := int(max(0, d).Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

func count(n int) string {
	if n >= 10000 {
		return fmt.Sprintf("%.1f万", float64(n)/10000)
	}
	return fmt.Sprint(n)
}

// Icons on a 24-point grid in the color of the text, as MySpotify's: the
// play marks, the heart and the star filled, the rest in a 1.75-point stroke.
func strokeIcon(paths string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">` + paths + `</svg>`))
}

func fillIcon(paths string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor">` + paths + `</svg>`))
}

const heartPath = `<path d="M19 14c1.5-1.5 3-3.2 3-5.5A5.5 5.5 0 0 0 16.5 3c-1.8 0-3 .5-4.5 2-1.5-1.5-2.7-2-4.5-2A5.5 5.5 0 0 0 2 8.5c0 2.3 1.5 4 3 5.5l7 7z"/>`

var (
	iconPlay       = fillIcon(`<path d="M7 4.6v14.8c0 .8.9 1.3 1.6.9l12-7.4c.6-.4.6-1.3 0-1.7l-12-7.4C7.9 3.3 7 3.8 7 4.6z"/>`)
	iconPause      = fillIcon(`<rect x="5.5" y="4" width="4.5" height="16" rx="1.4"/><rect x="14" y="4" width="4.5" height="16" rx="1.4"/>`)
	iconHeartFill  = fillIcon(heartPath)
	iconHeart      = strokeIcon(heartPath)
	iconStar       = fillIcon(`<path d="M12 2.8l2.8 5.7 6.3.9-4.6 4.4 1.1 6.3L12 17.1l-5.6 3 1.1-6.3L2.9 9.4l6.3-.9z"/>`)
	iconSearch     = strokeIcon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`)
	iconGrid       = strokeIcon(`<rect x="3.5" y="3.5" width="7" height="7" rx="1.5"/><rect x="13.5" y="3.5" width="7" height="7" rx="1.5"/><rect x="3.5" y="13.5" width="7" height="7" rx="1.5"/><rect x="13.5" y="13.5" width="7" height="7" rx="1.5"/>`)
	iconSpark      = strokeIcon(`<path d="M12 3v4"/><path d="M12 17v4"/><path d="M3 12h4"/><path d="M17 12h4"/><path d="m6 6 2.5 2.5"/><path d="m15.5 15.5 2.5 2.5"/><path d="m6 18 2.5-2.5"/><path d="m15.5 8.5 2.5-2.5"/>`)
	iconBack       = strokeIcon(`<path d="m15 18-6-6 6-6"/>`)
	iconComment    = fillIcon(`<path d="M12 3C6.5 3 2 6.8 2 11.5c0 2.6 1.4 4.9 3.6 6.5L5 21.5l4-2c.9.2 1.9.3 3 .3 5.5 0 10-3.8 10-8.5S17.5 3 12 3z"/>`)
	iconDownload   = strokeIcon(`<path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 21h14"/>`)
	iconCheck      = strokeIcon(`<path d="M20 6 9 17l-5-5"/>`)
	iconCompass    = strokeIcon(`<circle cx="12" cy="12" r="9"/><path d="m15.5 8.5-2 5-5 2 2-5z"/>`)
	iconFollow     = strokeIcon(`<circle cx="9" cy="8" r="4"/><path d="M2 20c0-3.5 3-6 7-6 1.3 0 2.5.3 3.5.8"/><path d="m15 17 2 2 4-4"/>`)
	iconFriends    = strokeIcon(`<circle cx="9" cy="8" r="4"/><path d="M2 20c0-3.5 3-6 7-6s7 2.5 7 6"/><path d="M16 4.2a4 4 0 0 1 0 7.6"/><path d="M19 14.5c1.8.9 3 2.9 3 5.5"/>`)
	iconSettings   = strokeIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z"/>`)
	iconUser       = strokeIcon(`<circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-7 8-7s8 3 8 7"/>`)
	iconLive       = strokeIcon(`<circle cx="12" cy="12" r="2"/><path d="M8.5 8.5a5 5 0 0 0 0 7"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M5.6 5.6a9 9 0 0 0 0 12.8"/><path d="M18.4 5.6a9 9 0 0 1 0 12.8"/>`)
	iconDrama      = strokeIcon(`<rect x="4" y="3" width="16" height="18" rx="2"/><path d="m10 9 5 3-5 3z"/>`)
	iconLater      = strokeIcon(`<path d="M4 6h12"/><path d="M4 12h8"/><path d="M4 18h6"/><circle cx="17" cy="16" r="4"/><path d="M17 14.5V16l1 1"/>`)
	iconLaterOn    = strokeIcon(`<path d="M4 6h12"/><path d="M4 12h8"/><path d="M4 18h6"/><path d="m14 16 2 2 4-4"/>`)
	iconPip        = strokeIcon(`<rect x="3" y="5" width="18" height="14" rx="2"/><rect x="12" y="12" width="7" height="5" rx="1"/>`)
	iconVolume     = strokeIcon(`<path d="M11 5 6 9H3v6h3l5 4z"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M18.5 5.5a9 9 0 0 1 0 13"/>`)
	iconMuted      = strokeIcon(`<path d="M11 5 6 9H3v6h3l5 4z"/><path d="m22 9-6 6"/><path d="m16 9 6 6"/>`)
	iconFillWindow = strokeIcon(`<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M8 10V8h2"/><path d="M16 14v2h-2"/>`)
	iconUnfill     = strokeIcon(`<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M10 8v2H8"/><path d="M14 16v-2h2"/>`)
	iconExpand     = strokeIcon(`<path d="M4 9V4h5"/><path d="M20 9V4h-5"/><path d="M4 15v5h5"/><path d="M20 15v5h-5"/>`)
	iconShrink     = strokeIcon(`<path d="M9 4v5H4"/><path d="M15 4v5h5"/><path d="M9 20v-5H4"/><path d="M15 20v-5h5"/>`)
	iconLayers     = strokeIcon(`<path d="m12 3 9 5-9 5-9-5z"/><path d="m3 13 9 5 9-5"/>`)
	iconShare      = fillIcon(`<path d="M13.5 4.5v3.6C7.2 8.8 3.6 12.7 3 19.5c2.3-3.2 5.4-4.9 10.5-5v3.9L21 11z"/>`)
	iconHeadphones = strokeIcon(`<path d="M3 18v-6a9 9 0 0 1 18 0v6"/><path d="M21 19a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3zM3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z"/>`)
	iconMore       = fillIcon(`<circle cx="5" cy="12" r="2"/><circle cx="12" cy="12" r="2"/><circle cx="19" cy="12" r="2"/>`)
	iconLink       = strokeIcon(`<path d="M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7"/><path d="M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7"/>`)
	iconGlobe      = strokeIcon(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18 14 14 0 0 1 0-18z"/>`)
	iconChat       = strokeIcon(`<path d="M22 2 11 13"/><path d="M22 2 15 22l-4-9-9-4z"/>`)
	iconBell       = strokeIcon(`<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>`)
	iconClose      = strokeIcon(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	iconNext       = strokeIcon(`<path d="m9 18 6-6-6-6"/>`)
	iconZoomIn     = strokeIcon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/><path d="M11 8v6"/><path d="M8 11h6"/>`)
	iconZoomOut    = strokeIcon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/><path d="M8 11h6"/>`)
	iconCopy       = strokeIcon(`<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)
	iconSmile      = strokeIcon(`<circle cx="12" cy="12" r="9"/><path d="M8.5 14.5c1 1.5 2.2 2.2 3.5 2.2s2.5-.7 3.5-2.2"/><circle cx="9" cy="9.5" r=".8" fill="currentColor"/><circle cx="15" cy="9.5" r=".8" fill="currentColor"/>`)
	iconImage       = strokeIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="m21 16-5-5-6 6-2-2-5 5"/>`)
	iconPlus        = strokeIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)
	iconChevronDown = strokeIcon(`<path d="m6 9 6 6 6-6"/>`)
)
