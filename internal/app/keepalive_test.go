package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hg"
	"github.com/egoist/mygo/ui"
)

type stubClockPlayer struct {
	playing bool
	pos     time.Duration
	dur     time.Duration
	err     error
	playCnt int
}

func (p *stubClockPlayer) Play()                       { p.playing = true; p.playCnt++ }
func (p *stubClockPlayer) Pause()                      { p.playing = false }
func (p *stubClockPlayer) Playing() bool               { return p.playing && p.err == nil }
func (p *stubClockPlayer) Close()                      { p.playing = false }
func (p *stubClockPlayer) Err() error                  { return p.err }
func (p *stubClockPlayer) Size() (int, int)            { return 160, 90 }
func (p *stubClockPlayer) Position() time.Duration     { return p.pos }
func (p *stubClockPlayer) Duration() time.Duration     { return p.dur }
func (p *stubClockPlayer) Seeking() bool               { return false }
func (p *stubClockPlayer) Seek(d time.Duration)        { p.pos = d }
func (p *stubClockPlayer) SetVolume(float64)           {}
func (p *stubClockPlayer) SetMuted(bool)               {}
func (p *stubClockPlayer) SetSpeed(float64)            {}

func TestBackgroundPlaybackDrivesAutoNextWhenOccluded(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := t0
	p := stub("推荐", 2)
	s0 := p.list[0]
	ready(t, s0)
	defer s0.vp.Close()
	s0.dec = &paced{}
	s0.dec.done.Store(int64(10 * time.Second))
	s0.lastAt = 10 * time.Second

	a := withRoots(&app{
		pages:    []*page{p},
		autoNext: true,
		posted:   make(chan func(), 16),
		nowFunc:  func() time.Time { return now },
	})

	// Foreground view ran recently: background tick should be a no-op.
	a.lastViewAt = now
	s0.dec.done.Store(0) // looped back to 0
	a.tickBackgroundPlayback(now.Add(400 * time.Millisecond))
	if p.idx != 0 {
		t.Fatalf("background tick advanced while foreground view was active: idx=%d", p.idx)
	}

	// Once window is occluded (lastViewAt stale > backgroundIdleAfter),
	// background tick drives watch() and autoNext step(1).
	now = t0.Add(2 * time.Second)
	a.tickBackgroundPlayback(now)
	if p.idx != 1 {
		t.Fatalf("background tick did not advance autoNext when occluded: idx=%d", p.idx)
	}
	a.release(p.list[0])
	a.release(p.list[1])
}

func TestBackgroundPlaybackDrivesHongguoAutoNext(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := t0
	vp := &stubClockPlayer{playing: true, pos: 60 * time.Second, dur: 60 * time.Second}
	hp := &hgPlayer{
		series: hg.Series{ID: "s1", Title: "测试短剧"},
		episodes: []hg.Episode{
			{ID: "ep1", Index: 1, Duration: 60 * time.Second},
			{ID: "ep2", Index: 2, Duration: 60 * time.Second},
		},
		epIdx: 0,
		pl:    players{vp: vp},
	}
	h := newHGApp(hg.Config{})
	h.player = hp
	h.stack = []*hgPage{{kind: hgPagePlayer, seriesID: "s1", series: hp.series, episodes: hp.episodes}}

	a := &app{
		mode:       modeHongguo,
		hg:         h,
		posted:     make(chan func(), 16),
		lastViewAt: t0,
		nowFunc:    func() time.Time { return now },
	}

	// Simulate window occluded for 2s and episode reaching EOF.
	now = t0.Add(2 * time.Second)
	a.tickBackgroundPlayback(now)

	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("background tick did not schedule Hongguo next episode")
	}
	if hp.epIdx != 1 {
		t.Fatalf("Hongguo episode did not advance in background: epIdx=%d", hp.epIdx)
	}
}

func TestLiveAutoReconnectRefreshesStreamsAndRespectsEndedAndPause(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := t0
	p := stub("直播", 1)
	s := p.list[0]
	s.loading = false
	s.v.Live = &dy.Live{
		RoomID: "100",
		WebRID: "9009",
		HLS:    "https://cdn.test/v1.m3u8",
		Streams: []dy.LiveStream{
			{Name: "原画", URL: "https://cdn.test/v1.m3u8", H264: true},
		},
	}
	s.liveFreshAt = t0

	var fetchCalls atomic.Int32
	var opened atomic.Int32
	var fetchErr error
	heldAwake := map[bool]int{}

	a := withRoots(&app{
		pages:          []*page{p},
		posted:         make(chan func(), 32),
		nowFunc:        func() time.Time { return now },
		reconnectDelay: func(int) time.Duration { return 15 * time.Millisecond },
		keepAwake: func(_ string, display bool) func() {
			heldAwake[display]++
			return func() { heldAwake[display]-- }
		},
		fetchLiveRoom: func(ctx context.Context, webRID string) (dy.Video, error) {
			fetchCalls.Add(1)
			if fetchErr != nil {
				return dy.Video{Live: &dy.Live{WebRID: webRID, Ended: true}}, fetchErr
			}
			return dy.Video{
				Live: &dy.Live{
					RoomID: "100",
					WebRID: webRID,
					HLS:    "https://cdn.test/v2.m3u8",
					Streams: []dy.LiveStream{
						{Name: "原画", URL: "https://cdn.test/v2.m3u8", H264: true},
					},
				},
			}, nil
		},
		openLive: func(ctx context.Context, url string, native bool) (players, error) {
			opened.Add(1)
			vp, err := ui.NewVideoPlayer(still{})
			return players{vp: vp}, err
		},
	})
	defer a.release(s)

	// 1. Live stream is initially healthy and shows a picture.
	vp1 := &stubClockPlayer{playing: true}
	s.vp = vp1
	tt := newTester(a)
	tt.Frame()
	if !s.hadPicture || s.reconnects != 0 {
		t.Fatalf("healthy live stream did not mark hadPicture: had=%v reconnects=%d", s.hadPicture, s.reconnects)
	}

	// 2. Mid-stream CDN disconnect / stall triggers auto-reconnect and keeps awake.
	vp1.err = errNoPicture
	tt.Frame()
	if !tt.HasText("直播断流，正在自动重连…") {
		t.Fatalf("expected auto-reconnect notice, got texts=%v", tt.Texts())
	}
	if !s.reconnecting() || s.reconnects != 1 {
		t.Fatalf("expected reconnect scheduled: reconnecting=%v count=%d", s.reconnecting(), s.reconnects)
	}
	if heldAwake[true] != 1 {
		t.Fatalf("expected KeepAwake held during live reconnect, got %v", heldAwake)
	}

	// Wait for reconnect timer + prepare goroutine to complete.
	deadline := time.Now().Add(2 * time.Second)
	for (s.vp == nil || s.vp == vp1 || s.vp.Err() != nil) && time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	if fetchCalls.Load() != 1 || opened.Load() != 1 || s.vp == nil || s.vp == vp1 || s.vp.Err() != nil {
		t.Fatalf("live reconnect failed: fetch=%d opened=%d vp=%v err=%v", fetchCalls.Load(), opened.Load(), s.vp, s.err)
	}

	// 3. After staying healthy past liveHealthyAfter, reconnect count resets to 0.
	tt.Frame()
	now = now.Add(liveHealthyAfter + time.Second)
	tt.Frame()
	if s.reconnects != 0 {
		t.Fatalf("expected reconnect counter reset after healthy window, got %d", s.reconnects)
	}

	// 4. If the host actually ended the broadcast during reconnect, stop retrying
	// and show 主播已下播.
	vp2 := &stubClockPlayer{playing: true}
	s.vp.Close()
	s.vp = vp2
	tt.Frame()
	fetchErr = dy.ErrLiveEnded
	vp2.err = errNoPicture
	tt.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for !errors.Is(s.err, dy.ErrLiveEnded) && time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	tt.Frame()
	if !errors.Is(s.err, dy.ErrLiveEnded) || s.reconnecting() || !tt.HasText("主播已下播") {
		t.Fatalf("ErrLiveEnded should stop reconnecting: err=%v reconnecting=%v texts=%v", s.err, s.reconnecting(), tt.Texts())
	}

	// 5. While paused, an errored live stream must NOT auto-reconnect.
	s.err = nil
	s.hadPicture = true
	s.reconnects = 0
	vp3 := &stubClockPlayer{playing: false, err: errNoPicture}
	s.vp = vp3
	a.paused = true
	tt.Frame()
	if s.reconnecting() || s.reconnects != 0 {
		t.Fatalf("paused live stream should not schedule reconnect: reconnecting=%v count=%d", s.reconnecting(), s.reconnects)
	}
}

func TestLiveReconnectStopsAfterMaxAttempts(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p := stub("直播", 1)
	s := p.list[0]
	s.loading = false
	s.hadPicture = true
	s.reconnects = liveMaxReconnects
	s.err = errors.New("cdn down")
	s.v.Live = &dy.Live{RoomID: "100", WebRID: "9009"}

	a := withRoots(&app{
		pages:   []*page{p},
		nowFunc: func() time.Time { return t0 },
	})
	tt := newTester(a)
	if s.reconnecting() || !tt.HasText("视频暂时无法播放") || !tt.HasText("重新加载") {
		t.Fatalf("after max reconnects expected manual reload UI: reconnecting=%v texts=%v", s.reconnecting(), tt.Texts())
	}
}

func TestVODMidPlaybackFailureSchedulesRecoveryWithResume(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p := stub("推荐", 1)
	s := p.list[0]
	s.loading = false
	s.v.ID = "vod-1"
	s.dec = &paced{}
	s.dec.done.Store(int64(37 * time.Second))
	vp := &stubClockPlayer{playing: true}
	s.vp = vp

	a := withRoots(&app{
		pages:          []*page{p},
		posted:         make(chan func(), 16),
		nowFunc:        func() time.Time { return t0 },
		reconnectDelay: func(int) time.Duration { return 15 * time.Millisecond },
	})
	defer a.release(s)

	tt := newTester(a)
	tt.Frame()
	if !s.hadPicture {
		t.Fatal("VOD did not record hadPicture")
	}

	vp.err = errors.New("expired cdn url")
	tt.Frame()
	if !s.reconnecting() || !tt.HasText("播放中断，正在自动恢复…") {
		t.Fatalf("VOD did not schedule auto-recovery: reconnecting=%v texts=%v", s.reconnecting(), tt.Texts())
	}

	// Let runReconnect fire; since PlayURL is empty, prepare() will fail after preserving resume & setting needRefresh.
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("VOD reconnect timer did not fire")
	}
	if s.resume != 37*time.Second {
		t.Fatalf("VOD reconnect lost resume position: got %v, want 37s", s.resume)
	}
	if !s.needRefresh && !s.loading {
		t.Fatalf("expected VOD reconnect to trigger reload with needRefresh: loading=%v needRefresh=%v", s.loading, s.needRefresh)
	}
	// Drain prepare completion cleanly.
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(time.Second):
	}
}

func TestSystemResumeReassertsUnpausedPlaybackOnly(t *testing.T) {
	p := stub("推荐", 1)
	s := p.list[0]
	vp := &stubClockPlayer{playing: false}
	s.vp = vp
	s.loading = false

	a := withRoots(&app{pages: []*page{p}})
	a.onSystemResume()
	if vp.playCnt != 1 || !vp.playing {
		t.Fatalf("onSystemResume did not resume unpaused player: playCnt=%d playing=%v", vp.playCnt, vp.playing)
	}

	// When user paused explicitly, system resume must NOT start playback.
	a.paused = true
	vp.playing = false
	vp.playCnt = 0
	a.onSystemResume()
	if vp.playCnt != 0 || vp.playing {
		t.Fatalf("onSystemResume unexpectedly resumed paused player: playCnt=%d playing=%v", vp.playCnt, vp.playing)
	}
}
