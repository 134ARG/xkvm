package native

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/134ARG/xkvm/internal/diagnostics"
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
	GetSessionInfo       func() diagnostics.SessionInfo
}

type NativeProxy struct {
	opts           NativeOptions
	binary         string
	child          atomic.Pointer[nativeChild]
	done           chan struct{}
	logDiagnostics func(string)
}

func NewNativeProxy(opts NativeOptions) (*NativeProxy, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if opts.MaxRestartAttempts == 0 {
		opts.MaxRestartAttempts = defaultMaxRestartAttempts
	}
	diag := diagnostics.New(diagnostics.Options{GetSessionInfo: opts.GetSessionInfo})
	return &NativeProxy{opts: opts, binary: binary, done: make(chan struct{}), logDiagnostics: diag.LogAll}, nil
}

// Start waits for hardware initialization. Once running, the monitor owns
// replacement and only publishes a child after its control handshake.
func (p *NativeProxy) Start(ctx context.Context) error {
	c, err := p.startProcess(ctx, false)
	if err != nil {
		return err
	}
	go p.monitor(ctx, c)
	return nil
}

// Wait joins the monitor after the application cancels its context.
func (p *NativeProxy) Wait() { <-p.done }

func (p *NativeProxy) startProcess(parent context.Context, restarted bool) (*nativeChild, error) {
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
	cmd := supervisor.ChildCommand(ctx, p.binary, "-subcomponent=native")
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
		return nil, fmt.Errorf("native startup: %w (exit: %v)", err, exitErr)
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

func (p *NativeProxy) monitor(ctx context.Context, c *nativeChild) {
	defer close(p.done)
	var attempts uint
	for {
		select {
		case state := <-c.states:
			if c.ctx.Err() == nil && p.opts.OnVideoStateChange != nil {
				p.opts.OnVideoStateChange(state)
			}
			continue
		case err := <-c.exit:
			p.child.Store(nil)
			if time.Since(c.started) >= stableRun {
				attempts = 0
			}
			if !supervisor.WaitForRetry(ctx, time.Second) {
				return
			}
			nativeLogger.Warn().Int("pid", c.pid).Err(err).Msg("native exited")
			p.logDiagnostics("crash")
		}
		for {
			if ctx.Err() != nil {
				return
			}
			if attempts >= p.opts.MaxRestartAttempts {
				nativeLogger.Fatal().Uint("attempts", attempts).Msg(supervisor.FailsafeReasonVideoMaxRestartAttemptsReached)
				return
			}
			attempts++
			next, err := p.startProcess(ctx, true)
			if err == nil {
				c = next
				break
			}
			if ctx.Err() != nil {
				return
			}
			nativeLogger.Error().Err(err).Uint("attempt", attempts).Msg("native restart failed")
			if attempts < p.opts.MaxRestartAttempts && !supervisor.WaitForRetry(ctx, 5*time.Second) {
				return
			}
		}
	}
}
