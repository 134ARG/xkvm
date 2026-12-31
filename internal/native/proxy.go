package native

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/134ARG/xkvm/internal/supervisor"
	"github.com/134ARG/xkvm/internal/videostream"
)

const (
	defaultMaxRestartAttempts = 5
	stableRun                 = time.Minute
)

type NativeOptions struct {
	DefaultBitrateKbps   int32
	MaxRestartAttempts   uint
	OnVideoStateChange   func(VideoState)
	OnVideoFrameReceived func(videostream.Frame)
	OnReady              func(restarted bool) error
}

type NativeProxy struct {
	opts    NativeOptions
	child   atomic.Pointer[nativeChild]
	retry   chan struct{}
	faulted atomic.Bool
	done    chan struct{}
}

func NewNativeProxy(opts NativeOptions) *NativeProxy {
	if opts.MaxRestartAttempts == 0 {
		opts.MaxRestartAttempts = defaultMaxRestartAttempts
	}
	return &NativeProxy{opts: opts, retry: make(chan struct{}, 1), done: make(chan struct{})}
}

func (p *NativeProxy) Available() bool {
	c := p.child.Load()
	return c != nil && c.ctx.Err() == nil
}

// Only a faulted monitor accepts a retry. Never kill a working encoder or
// queue requests for a future failure.
func (p *NativeProxy) Retry() error {
	if !p.faulted.CompareAndSwap(true, false) {
		return fmt.Errorf("video is not awaiting a retry")
	}
	p.retry <- struct{}{}
	return nil
}

func (p *NativeProxy) Start(ctx context.Context) { go p.monitor(ctx) }
func (p *NativeProxy) Wait()                     { <-p.done }

func (p *NativeProxy) startProcess(parent context.Context, restarted bool) (*nativeChild, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	control, childControl, err := socketPair("native-control")
	if err != nil {
		return nil, err
	}
	video, childVideo, err := socketPair("native-video")
	if err != nil {
		_ = control.Close()
		_ = childControl.Close()
		return nil, err
	}

	ctx, cancel := context.WithCancel(parent)
	c := &nativeChild{
		ctx:     ctx,
		stop:    cancel,
		control: control,
		slot:    make(chan struct{}, 1),
		replies: make(chan reply),
		states:  make(chan VideoState, 1),
		exit:    make(chan error, 1),
	}
	context.AfterFunc(ctx, func() {
		_ = control.Close()
		_ = video.Close()
	})
	cmd := supervisor.ChildCommand(ctx, binary, "-subcomponent=native")
	cmd.ExtraFiles = []*os.File{childControl, childVideo}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Start()
	// Do not keep copies of the child's endpoints: EOF belongs to this generation.
	_ = childControl.Close()
	_ = childVideo.Close()
	if err != nil {
		cancel()
		return nil, err
	}
	c.pid = cmd.Process.Pid
	go func() {
		err := cmd.Wait()
		cancel()
		c.exit <- err
	}()
	go c.readControl()
	_, err = c.call(command{Op: "init", Bitrate: p.opts.DefaultBitrateKbps}, startTimeout)
	if err == nil {
		p.child.Store(c)
		go p.readFrames(c, video)
		if p.opts.OnReady != nil {
			err = p.opts.OnReady(restarted)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		p.child.CompareAndSwap(c, nil)
		cancel()
		exitErr := <-c.exit
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		if errors.Is(err, context.Canceled) && exitErr != nil {
			err = exitErr
		}
		return nil, fmt.Errorf("native startup: %w", err)
	}
	c.started = time.Now()
	nativeLogger.Info().Int("pid", c.pid).Msg("native ready")
	return c, nil
}

func (p *NativeProxy) readFrames(c *nativeChild, video net.Conn) {
	defer c.stop()
	buf := make([]byte, videostream.MaxFrameSize)
	for {
		frame, err := videostream.ReadFrame(video, buf)
		if err != nil || c.ctx.Err() != nil {
			return
		}
		if p.opts.OnVideoFrameReceived != nil {
			p.opts.OnVideoFrameReceived(frame)
		}
	}
}

func (p *NativeProxy) report(state VideoState) {
	if p.opts.OnVideoStateChange != nil {
		p.opts.OnVideoStateChange(state)
	}
}

// A live helper and a locked HDMI signal are different things. Never
// interpret "no signal" as a reason to restart the video process.
func (p *NativeProxy) watch(c *nativeChild) error {
	var state VideoState
	select {
	case state = <-c.states:
	default:
	}
	for {
		if c.ctx.Err() == nil {
			state.Phase = VideoReady
			p.report(state)
		}
		select {
		case state = <-c.states:
		case err := <-c.exit:
			p.child.Store(nil)
			if err == nil {
				return fmt.Errorf("native exited unexpectedly")
			}
			return err
		}
	}
}

// Initial setup and runtime recovery share one retry budget. Exhausting it
// parks this goroutine, not the application or its USB and WebRTC sessions.
func (p *NativeProxy) monitor(ctx context.Context) {
	defer close(p.done)
	defer p.faulted.Store(false)
	if os.Getenv("XKVM_DISABLE_VIDEO") == "1" {
		p.report(VideoState{Phase: VideoDisabled})
		return
	}

	limit := p.opts.MaxRestartAttempts
	var attempts uint
	restarted := false
	p.report(VideoState{Phase: VideoRecovering, Limit: limit})
	for ctx.Err() == nil {
		c, err := p.startProcess(ctx, restarted)
		delay := 5 * time.Second
		if err == nil {
			err = p.watch(c)
			if time.Since(c.started) >= stableRun {
				attempts = 0
			}
			delay = time.Second
		}
		if ctx.Err() != nil {
			return
		}
		restarted = true
		if attempts >= limit {
			nativeLogger.Error().Uint("attempts", attempts).Err(err).Msg("video retries exhausted; awaiting manual restart")
			p.faulted.Store(true)
			p.report(VideoState{Phase: VideoFaulted, Detail: err.Error(), Attempt: attempts, Limit: limit})
			select {
			case <-ctx.Done():
				return
			case <-p.retry:
				attempts = 0
			}
			p.report(VideoState{Phase: VideoRecovering, Limit: limit})
			continue
		}
		attempts++
		nativeLogger.Warn().Uint("attempt", attempts).Err(err).Msg("retrying video")
		p.report(VideoState{Phase: VideoRecovering, Detail: err.Error(), Attempt: attempts, Limit: limit})
		if !supervisor.WaitForRetry(ctx, delay) {
			return
		}
	}
}
