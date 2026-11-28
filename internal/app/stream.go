package app

import (
	"errors"
	"io"
	"log"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

type videoPlayer interface {
	Play()
	Pause()
	Playing() bool
	Close()
	Err() error
	Size() (int, int)
}

// AVPlayer already schedules frames. Drawing its current one on the UI thread
// needs one RGBA buffer, without VideoPlayer's copied first/ahead/free frames.
// On Windows, engine holds a mygo/ui/video player backed by Media Foundation
// and D3D11 shared GPU textures (zero CPU pixel copies).
type streamPlayer struct {
	live                 *media.Live
	engine               *ui.VideoPlayer
	bitmap               *ui.Bitmap
	layer                *media.Layer
	native               bool
	width, height        int
	loop, paused, closed bool
	err                  error
	// lastUpdate is when the player last moved on, waitFrom since when it
	// has played with no new picture.
	lastUpdate, waitFrom time.Time
	lastPos              time.Duration
	hasPos               bool
}

// noPictureFor is how long a playing stream may show no new picture.
// staleUpdateGap resets stall timing after a player has been dormant/held.
const (
	noPictureFor   = 20 * time.Second
	staleUpdateGap = 5 * time.Second
)

var errNoPicture = errors.New("media: the stream sent no picture for 20 s")

func newStreamPlayer(live *media.Live, loop bool) (*streamPlayer, error) {
	if vp := live.Player(); vp != nil {
		live.SetLoop(loop) // through live, which a cancel may be closing
		return &streamPlayer{live: live, engine: vp, loop: loop}, nil
	}
	f, err := live.Next()
	if err != nil {
		return nil, err
	}
	return &streamPlayer{live: live, bitmap: ui.NewBitmap(f.Image), loop: loop, width: f.Image.Bounds().Dx(), height: f.Image.Bounds().Dy()}, nil
}

// newNativePlayer is for media.OpenNative: AVPlayerLayer draws the first
// picture itself, so only wait until the item can play.
func newNativePlayer(live *media.Live, loop bool) (*streamPlayer, error) {
	w, h, err := live.WaitReady()
	if err != nil {
		return nil, err
	}
	return &streamPlayer{live: live, native: true, loop: loop, width: w, height: h}, nil
}

func (p *streamPlayer) Play() {
	p.paused = false
	p.lastUpdate = time.Time{}
	p.hasPos = false
	if p.engine != nil {
		p.live.Play()
	}
}
func (p *streamPlayer) Pause() {
	p.paused = true
	p.hasPos = false
	if p.engine != nil {
		p.live.Pause()
	}
}
func (p *streamPlayer) Playing() bool { return !p.paused && !p.closed && p.Err() == nil }
func (p *streamPlayer) Err() error {
	if p.err != nil {
		return p.err
	}
	if p.engine != nil {
		return p.engine.Err()
	}
	return nil
}
func (p *streamPlayer) Size() (int, int) {
	if p.engine != nil {
		return p.engine.Size()
	}
	return p.width, p.height
}
func (p *streamPlayer) Close() {
	p.closed = true
	if p.layer != nil {
		p.layer.Close()
		p.layer = nil
	}
	p.bitmap = nil
	p.live.Close()
}

func (p *streamPlayer) enableNative() {
	if !p.native || p.layer != nil || p.closed {
		return
	}
	var err error
	p.layer, err = p.live.NewLayer()
	if err != nil {
		p.fallback(err)
	}
}

func (p *streamPlayer) fallback(reason error) {
	log.Printf("native video unavailable, using pixels: %v", reason)
	if p.layer != nil {
		p.layer.Close()
		p.layer = nil
	}
	p.native = false
	if err := p.live.UsePixels(); err != nil {
		p.err = err
		return
	}
	if p.loop {
		p.live.Seek(p.live.Position())
	}
	p.waitFrom = time.Now()
}

// update also runs while listening with the picture hidden or in background,
// so loops, silent-pause recovery, and stall detection still happen.
func (p *streamPlayer) update() {
	if p.closed || (p.err != nil && !errors.Is(p.err, errNoPicture)) {
		return
	}
	if p.engine != nil {
		p.live.Sync()
		p.watch(time.Now())
		return
	}
	now := time.Now()
	stale := p.lastUpdate.IsZero() || now.Sub(p.lastUpdate) > staleUpdateGap
	if p.paused || stale || p.waitFrom.IsZero() {
		p.waitFrom = now
		p.hasPos = false
	}
	p.lastUpdate = now
	f, err := p.live.Frame()
	if err == io.EOF && p.loop {
		err = p.live.Rewind()
		p.waitFrom = now
		p.hasPos = false
	}
	if err != nil {
		p.err = err
		return
	}
	if f.Image != nil {
		if p.bitmap == nil {
			p.bitmap = ui.NewBitmap(f.Image)
		} else {
			p.bitmap.Update(f.Image)
		}
		p.waitFrom = now
		if errors.Is(p.err, errNoPicture) {
			p.err = nil
		}
	} else if p.native {
		hasLayer := p.layer != nil
		ready := hasLayer && p.layer.Ready()
		hidden := hasLayer && p.layer.Hidden()
		p.watchNative(now, hasLayer, ready, hidden, p.live.Seeking(), p.live.Position(), stale)
	} else if now.Sub(p.waitFrom) > noPictureFor {
		p.err = errNoPicture
	}
}

// watchNative tracks playback health for AVPlayerLayer streams: once ready (or
// running audio-only while hidden), it verifies that the playback clock keeps
// advancing instead of masking a frozen live stream behind a permanently ready
// layer.
func (p *streamPlayer) watchNative(now time.Time, hasLayer, ready, hidden, seeking bool, pos time.Duration, stale bool) {
	if p.paused || stale || seeking || (hasLayer && hidden && !ready) {
		p.waitFrom = now
		p.hasPos = false
		if errors.Is(p.err, errNoPicture) && (p.paused || seeking || (hasLayer && hidden && !ready)) {
			p.err = nil
		}
		return
	}
	if hasLayer && !ready && !hidden {
		// Waiting for the first picture on a visible native layer.
		p.hasPos = false
		if p.waitFrom.IsZero() {
			p.waitFrom = now
		}
		if now.Sub(p.waitFrom) > noPictureFor {
			p.err = errNoPicture
		}
		return
	}
	if !p.hasPos {
		p.lastPos, p.hasPos = pos, true
		p.waitFrom = now
		if errors.Is(p.err, errNoPicture) {
			p.err = nil
		}
		return
	}
	if pos != p.lastPos {
		p.lastPos = pos
		p.waitFrom = now
		if errors.Is(p.err, errNoPicture) {
			p.err = nil
		}
		return
	}
	if p.waitFrom.IsZero() {
		p.waitFrom = now
	}
	if now.Sub(p.waitFrom) > noPictureFor {
		p.err = errNoPicture
	}
}

// watch fails an engine's player that has played where it shows with no
// picture for noPictureFor: none yet, or a stream stuck buffering or frozen.
func (p *streamPlayer) watch(now time.Time) {
	p.watchState(now, p.engine.Ready(), p.engine.Buffering(), p.engine.Position())
}

func (p *streamPlayer) watchState(now time.Time, ready, buffering bool, pos time.Duration) {
	stale := p.lastUpdate.IsZero() || now.Sub(p.lastUpdate) > staleUpdateGap
	first := !p.hasPos
	advancing := p.hasPos && pos != p.lastPos
	p.lastPos, p.hasPos = pos, true
	playing := ready && (advancing || (!buffering && first))
	if p.paused || stale || p.waitFrom.IsZero() || playing {
		p.waitFrom = now
		if errors.Is(p.err, errNoPicture) && playing {
			p.err = nil
		}
	}
	p.lastUpdate = now
	if p.err == nil && !p.paused && now.Sub(p.waitFrom) > noPictureFor {
		p.err = errNoPicture
	}
}

// pictureWait is how long p had played with no new picture when it last
// moved on: it does not grow while nothing shows it.
func pictureWait(p videoPlayer) time.Duration {
	if s, ok := p.(*streamPlayer); ok {
		return s.lastUpdate.Sub(s.waitFrom)
	}
	return 0
}

func video(c *ui.Context, p videoPlayer) ui.Element {
	if s, ok := p.(*streamPlayer); ok {
		if s.engine != nil {
			s.live.Sync()
			s.watch(time.Now())
			return ui.Video(c, s.engine)
		}
		s.update()
		if s.Playing() || s.live.Seeking() {
			c.AnimationFrame()
		}
		if s.bitmap == nil {
			return ui.Box(c)
		}
		return ui.Image(c, s.bitmap)
	}
	if vp, ok := p.(*ui.VideoPlayer); ok {
		return ui.Video(c, vp)
	}
	return ui.Box(c)
}
