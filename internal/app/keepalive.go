package app

import (
	"errors"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/dy"
	"douyin/internal/media"
)

const (
	playbackPumpInterval = 500 * time.Millisecond
	backgroundIdleAfter  = 1200 * time.Millisecond
	liveHealthyAfter     = 30 * time.Second
	vodHealthyAfter      = 15 * time.Second
	liveMaxReconnects    = 6
	vodMaxReconnects     = 3
)

var reconnectBackoff = []time.Duration{
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	15 * time.Second,
	30 * time.Second,
	30 * time.Second,
}

func (a *app) now() time.Time {
	if a.nowFunc != nil {
		return a.nowFunc()
	}
	return time.Now()
}

func (a *app) nextReconnectDelay(attempt int) time.Duration {
	if a.reconnectDelay != nil {
		return a.reconnectDelay(attempt)
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(reconnectBackoff) {
		return reconnectBackoff[len(reconnectBackoff)-1]
	}
	return reconnectBackoff[attempt]
}

func (s *slot) cancelReconnect() {
	if s.reconnectTimer != nil {
		s.reconnectTimer.Stop()
		s.reconnectTimer = nil
	}
	s.reconnectAt = time.Time{}
}

func (s *slot) reconnecting() bool {
	return s.reconnectTimer != nil || (s.loading && s.reconnects > 0)
}

// startPlaybackKeepAlive drives playback maintenance while the window is
// occluded or minimized (where MyGo pauses UI frame builds) and recovers
// playback after system sleep/unlock events.
func (a *app) startPlaybackKeepAlive() {
	if a.pumpStop != nil || a.win == nil {
		return
	}
	stop := make(chan struct{})
	a.pumpStop = stop
	go func() {
		ticker := time.NewTicker(playbackPumpInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.call(func() {
					if a.pumpStop != stop {
						return
					}
					a.tickBackgroundPlayback(a.now())
				})
			}
		}
	}()
	a.powerUnsubs = append(a.powerUnsubs,
		mygo.Power.OnResume(func() { a.post(a.onSystemResume) }),
		mygo.Power.OnUnlockScreen(func() { a.post(a.onSystemResume) }),
	)
}

func (a *app) stopPlaybackKeepAlive() {
	if a.pumpStop != nil {
		close(a.pumpStop)
		a.pumpStop = nil
	}
	for _, off := range a.powerUnsubs {
		if off != nil {
			off()
		}
	}
	a.powerUnsubs = nil
}

// tickBackgroundPlayback advances active playback housekeeping when the UI
// view has not built recently (e.g. window hidden, minimized, covered by
// another full-screen app, or audio-only 听抖音 in the background).
func (a *app) tickBackgroundPlayback(now time.Time) {
	if !a.lastViewAt.IsZero() && now.Sub(a.lastViewAt) < backgroundIdleAfter {
		return
	}
	switch a.mode {
	case modeDouyin:
		if len(a.pages) == 0 {
			return
		}
		p := a.cur()
		if !p.plays() || p.idx >= len(p.list) {
			a.syncAwake()
			return
		}
		s := p.list[p.idx]
		if a.paused {
			a.syncAwake()
			return
		}
		if s.vp != nil {
			at := s.at()
			if s.v.Live == nil {
				if a.watch(s, at) {
					a.lastNav = time.Time{}
					a.step(1)
					a.redraw()
					a.syncAwake()
					return
				}
			}
		}
		if !a.switchStream(s) {
			a.maintainPlayback(s, now)
		}
		a.syncAwake()
	case modeHongguo:
		if !a.hgPlaying() || a.hg == nil || a.hg.player == nil {
			a.syncAwake()
			return
		}
		hp := a.hg.player
		if !hp.paused && !hp.finished && hp.pl.vp != nil {
			at := hp.at()
			dur := hp.duration()
			a.hgTick(hp, at, dur)
		}
		a.syncAwake()
	}
}

// onSystemResume nudges active players after macOS/Windows wake or screen
// unlock in case the OS paused AVPlayer / Media Foundation or dropped a live
// CDN connection during sleep.
func (a *app) onSystemResume() {
	now := a.now()
	switch a.mode {
	case modeDouyin:
		if a.paused || len(a.pages) == 0 {
			return
		}
		p := a.cur()
		if !p.plays() || p.idx >= len(p.list) {
			return
		}
		s := p.list[p.idx]
		if s.vp != nil {
			a.sync()
		}
		if !a.switchStream(s) {
			a.maintainPlayback(s, now)
		}
		a.syncAwake()
	case modeHongguo:
		if a.hgPlaying() && a.hg != nil && a.hg.player != nil {
			hp := a.hg.player
			if !hp.paused && !hp.finished && hp.pl.vp != nil {
				volumeNow.Store(a.loudness())
				hp.playMedia(a.loudness(), a.muted)
			}
		}
		a.syncAwake()
	}
}

// maintainPlayback tracks healthy playback for s and schedules automatic
// recovery (with fresh stream URLs and exponential backoff) if a live room or
// VOD stream drops or stalls after it had already started playing. It reports
// whether automatic recovery is currently pending or in flight.
func (a *app) maintainPlayback(s *slot, now time.Time) bool {
	if s == nil {
		return false
	}
	if a.paused {
		return false
	}
	err := s.err
	if s.vp != nil && s.vp.Err() != nil {
		err = s.vp.Err()
	}
	if err == nil {
		if s.vp != nil && (videoPictureReady(s.vp) || a.listen) {
			s.hadPicture = true
			if s.healthyAt.IsZero() {
				s.healthyAt = now
			}
			window := vodHealthyAfter
			if s.v.Live != nil {
				window = liveHealthyAfter
			}
			if s.reconnects > 0 && now.Sub(s.healthyAt) >= window {
				s.reconnects = 0
			}
			s.cancelReconnect()
			return false
		}
		return s.reconnecting()
	}
	s.healthyAt = time.Time{}
	if errors.Is(err, dy.ErrLiveEnded) || errors.Is(err, media.ErrNoSystemPlayer) {
		s.cancelReconnect()
		return false
	}
	if !s.hadPicture || s.loading {
		return s.reconnecting()
	}
	maxAttempts := vodMaxReconnects
	if s.v.Live != nil {
		maxAttempts = liveMaxReconnects
	}
	if s.reconnects >= maxAttempts {
		return false
	}
	if s.reconnectTimer != nil {
		return true
	}
	attempt := s.reconnects
	delay := a.nextReconnectDelay(attempt)
	s.reconnects++
	s.reconnectAt = now.Add(delay)
	gen := s.loadGen
	s.reconnectTimer = time.AfterFunc(delay, func() {
		a.post(func() { a.runReconnect(s, gen) })
	})
	return true
}

func (a *app) runReconnect(s *slot, gen int) {
	s.reconnectTimer = nil
	s.reconnectAt = time.Time{}
	if a.mode != modeDouyin || a.paused || len(a.pages) == 0 {
		return
	}
	p := a.cur()
	if !p.plays() || p.idx >= len(p.list) || p.list[p.idx] != s || s.loading || s.loadGen != gen {
		return
	}
	attempts := s.reconnects
	resume := s.resume
	if s.v.Live == nil && s.vp != nil {
		resume = s.at()
	}
	a.release(s)
	s.hadPicture = true
	s.reconnects = attempts
	if s.v.Live != nil {
		s.liveFreshAt = time.Time{}
		s.liveFrom = 0
	} else {
		s.resume = resume
		s.needRefresh = true
	}
	a.prepare(s)
}
