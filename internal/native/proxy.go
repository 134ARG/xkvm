package native

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/134ARG/xkvm/internal/diagnostics"
	"github.com/134ARG/xkvm/internal/supervisor"
	"github.com/134ARG/xkvm/internal/utils"
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/rs/zerolog"
)

const (
	defaultMaxRestartAttempts uint = 5
)

type nativeProxyOptions struct {
	Disable               bool          `env:"XKVM_NATIVE_DISABLE"`
	DefaultBitrateKbps    int32         `env:"XKVM_NATIVE_DEFAULT_BITRATE_KBPS"`
	CtrlUnixSocket        string        `env:"XKVM_NATIVE_CTRL_UNIX_SOCKET"`
	VideoStreamUnixSocket string        `env:"XKVM_NATIVE_VIDEO_STREAM_UNIX_SOCKET"`
	BinaryPath            string        `env:"XKVM_NATIVE_BINARY_PATH"`
	LoggerLevel           zerolog.Level `env:"XKVM_NATIVE_LOGGER_LEVEL"`
	HandshakeMessage      string        `env:"XKVM_NATIVE_HANDSHAKE_MESSAGE"`
	MaxRestartAttempts    uint

	OnVideoFrameReceived func(frame videostream.Frame)
	OnVideoStateChange   func(state VideoState)
	OnNativeRestart      func()
	GetSessionInfo       func() diagnostics.SessionInfo
}

func randomId(binaryLength int) string {
	s := make([]byte, binaryLength)
	_, err := rand.Read(s)
	if err != nil {
		nativeLogger.Error().Err(err).Msg("failed to generate random ID")
		return strings.Repeat("0", binaryLength*2) // return all zeros if error
	}
	return hex.EncodeToString(s)
}

func (n *NativeOptions) toProxyOptions() *nativeProxyOptions {
	// random 16 bytes hex string
	handshakeMessage := randomId(16)
	maxRestartAttempts := defaultMaxRestartAttempts
	if n.MaxRestartAttempts > 0 {
		maxRestartAttempts = n.MaxRestartAttempts
	}
	return &nativeProxyOptions{
		DefaultBitrateKbps:   n.DefaultBitrateKbps,
		OnVideoFrameReceived: n.OnVideoFrameReceived,
		OnVideoStateChange:   n.OnVideoStateChange,
		OnNativeRestart:      n.OnNativeRestart,
		GetSessionInfo:       n.GetSessionInfo,
		HandshakeMessage:     handshakeMessage,
		MaxRestartAttempts:   maxRestartAttempts,
	}
}

// NativeProxy is a proxy that communicates with a separate native process
type NativeProxy struct {
	videoStreamListener net.Listener
	binaryPath          string
	done                chan struct{}

	client   *GRPCClient
	clientMu sync.RWMutex

	logger         *zerolog.Logger
	options        *nativeProxyOptions
	logDiagnostics func(string)
	restarts       uint
}

// NewNativeProxy creates a new NativeProxy that spawns a separate process
func NewNativeProxy(opts NativeOptions) (*NativeProxy, error) {
	proxyOptions := opts.toProxyOptions()
	proxyOptions.VideoStreamUnixSocket = fmt.Sprintf("@xkvm/native/video-stream/%s", randomId(4))

	// Get the current executable path to spawn itself
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to get executable path: %w", err)
	}

	// Initialize diagnostics with session info callback
	diag := diagnostics.New(diagnostics.Options{
		GetSessionInfo: proxyOptions.GetSessionInfo,
	})

	proxy := &NativeProxy{
		done:           make(chan struct{}),
		binaryPath:     exePath,
		logger:         nativeLogger,
		options:        proxyOptions,
		logDiagnostics: diag.LogAll,
		restarts:       0,
	}

	return proxy, nil
}

func (p *NativeProxy) startVideoStreamListener() error {
	if p.videoStreamListener != nil {
		return fmt.Errorf("native proxy already started")
	}

	logger := p.logger.With().Str("socketPath", p.options.VideoStreamUnixSocket).Logger()
	listener, err := net.Listen("unix", p.options.VideoStreamUnixSocket)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to start video stream listener")
		return fmt.Errorf("failed to start video stream listener: %w", err)
	}
	logger.Info().Msg("video stream listener started")
	p.videoStreamListener = listener

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					logger.Warn().Err(err).Msg("failed to accept socket")
				}
				return
			}

			logger.Info().Msg("video stream socket accepted")
			go p.handleVideoFrame(conn)
		}
	}()

	return nil
}

// Only os/exec's stdout copier calls Write. Closing the channel cannot
// block that copier if shutdown races the child's ready message.
type nativeProxyStdoutHandler struct {
	ready     chan struct{}
	handshake string
}

func (w *nativeProxyStdoutHandler) Write(data []byte) (int, error) {
	if w.handshake != "" && strings.Contains(string(data), w.handshake) {
		w.handshake = ""
		close(w.ready)
		return len(data), nil
	}
	return os.Stdout.Write(data)
}

func (p *NativeProxy) handleVideoFrame(conn net.Conn) {
	defer conn.Close()

	buf := make([]byte, videostream.MaxFrameSize)
	for {
		frame, err := videostream.ReadFrame(conn, buf)
		if err != nil {
			if err != io.EOF {
				p.logger.Warn().Err(err).Msg("failed to read video frame")
			}
			return
		}
		p.options.OnVideoFrameReceived(frame)
	}
}

// Start returns once the first child is ready. The application owns ctx;
// only the monitor restarts a child, and only one goroutine calls cmd.Wait.
func (p *NativeProxy) Start(ctx context.Context) error {
	if err := p.startVideoStreamListener(); err != nil {
		return err
	}
	child, err := p.startProcess(ctx)
	if err != nil {
		_ = p.videoStreamListener.Close()
		return fmt.Errorf("failed to start native process: %w", err)
	}
	go p.monitorProcess(ctx, child)
	return nil
}

// Wait joins the monitor after its application context has been canceled.
func (p *NativeProxy) Wait() { <-p.done }

type nativeChild struct {
	pid  int
	exit <-chan error
}

func (p *NativeProxy) startProcess(parent context.Context) (*nativeChild, error) {
	opts := *p.options
	opts.CtrlUnixSocket = fmt.Sprintf("xkvm/native/grpc/%s", randomId(4))
	envArgs, err := utils.MarshalEnv(&opts)
	if err != nil {
		return nil, fmt.Errorf("marshal native environment: %w", err)
	}

	ctx, cancel := context.WithCancel(parent)
	cmd := supervisor.ChildCommand(ctx, p.binaryPath, "-subcomponent=native")
	cmd.Env = append(os.Environ(), envArgs...)
	ready := make(chan struct{})
	cmd.Stdout = &nativeProxyStdoutHandler{ready: ready, handshake: opts.HandshakeMessage}
	cmd.Stderr = os.Stderr

	// Keep the spawning thread alive while installing Pdeathsig.
	runtime.LockOSThread()
	err = cmd.Start()
	runtime.UnlockOSThread()
	if err != nil {
		cancel()
		return nil, err
	}

	exit := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		cancel() // Interrupt the handshake or readiness check on early exit.
		exit <- err
	}()
	logger := p.logger.With().Int("pid", cmd.Process.Pid).Logger()
	logger.Info().Msg("native process started")

	client, err := p.connect(ctx, ready, opts.CtrlUnixSocket, &logger)
	if err != nil {
		cancel()
		childErr := <-exit
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		if childErr != nil && errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("native exited before ready: %w", childErr)
		}
		return nil, err
	}
	p.clientMu.Lock()
	p.client = client
	p.clientMu.Unlock()
	return &nativeChild{pid: cmd.Process.Pid, exit: exit}, nil
}

func (p *NativeProxy) connect(ctx context.Context, ready <-chan struct{}, socket string, logger *zerolog.Logger) (*GRPCClient, error) {
	select {
	case <-ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p.logDiagnostics("handshake")
		return nil, fmt.Errorf("handshake not completed within 10 seconds")
	}
	client, err := NewGRPCClient(ctx, grpcClientOptions{SocketPath: socket, Logger: logger, OnVideoStateChange: p.options.OnVideoStateChange})
	if err != nil {
		return nil, fmt.Errorf("create gRPC client: %w", err)
	}
	if err = client.WaitReady(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("wait for native ready: %w", err)
	}
	return client, nil
}

func (p *NativeProxy) closeClient() {
	p.clientMu.Lock()
	client := p.client
	p.client = nil
	p.clientMu.Unlock()
	if client != nil {
		if err := client.Close(); err != nil {
			p.logger.Warn().Err(err).Msg("failed to close gRPC client")
		}
	}
}

func (p *NativeProxy) monitorProcess(ctx context.Context, child *nativeChild) {
	defer close(p.done)
	defer p.videoStreamListener.Close()
	for {
		err := <-child.exit
		p.closeClient()
		// A group-wide TERM can reach a helper just before the application's
		// signal handler. Use the existing restart delay before classifying it.
		if !supervisor.WaitForRetry(ctx, time.Second) {
			return
		}
		p.logger.Warn().Int("pid", child.pid).Err(err).Msg("native process exited, restarting ...")
		p.logDiagnostics("crash")

		for {
			if ctx.Err() != nil {
				return
			}
			p.restarts++
			if p.restarts >= p.options.MaxRestartAttempts {
				p.logger.Fatal().Uint("attempt", p.restarts).Msgf("max restart attempts reached, exiting: %s", supervisor.FailsafeReasonVideoMaxRestartAttemptsReached)
				return
			}
			child, err = p.startProcess(ctx)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			p.logger.Error().Err(err).Msg("failed to restart native process")
			if !supervisor.WaitForRetry(ctx, 5*time.Second) {
				return
			}
		}
		if ctx.Err() == nil && p.options.OnNativeRestart != nil {
			go p.options.OnNativeRestart()
		}
	}
}

func zeroValue[V string | bool | int32]() V {
	var v V
	return v
}

func nativeProxyClientExec[K comparable, V string | bool | int32](p *NativeProxy, fn func(*GRPCClient) (V, error)) (V, error) {
	p.clientMu.RLock()
	defer p.clientMu.RUnlock()

	if p.client == nil {
		return zeroValue[V](), fmt.Errorf("gRPC client not initialized")
	}

	return fn(p.client)
}

func nativeProxyClientExecWithoutArgument(p *NativeProxy, fn func(*GRPCClient) error) error {
	p.clientMu.RLock()
	defer p.clientMu.RUnlock()

	if p.client == nil {
		return fmt.Errorf("gRPC client not initialized")
	}

	return fn(p.client)
}

// Implement all Native methods by forwarding to gRPC client
func (p *NativeProxy) VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
	return nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		return client.VideoSetRateControl(bitrateKbps, cbr, gop, maxReencode)
	})
}

func (p *NativeProxy) VideoGetBitrateKbps() (int32, error) {
	return nativeProxyClientExec[int32](p, func(client *GRPCClient) (int32, error) {
		return client.VideoGetBitrateKbps()
	})
}

func (p *NativeProxy) VideoSetEncoder(encoder int32) error {
	return nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		return client.VideoSetEncoder(encoder)
	})
}

func (p *NativeProxy) VideoGetEncoder() (int32, error) {
	return nativeProxyClientExec[int32](p, func(client *GRPCClient) (int32, error) {
		return client.VideoGetEncoder()
	})
}

func (p *NativeProxy) VideoSetEDID(edid string) error {
	return nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		return client.VideoSetEDID(edid)
	})
}

func (p *NativeProxy) VideoGetEDID() (string, error) {
	return nativeProxyClientExec[string](p, func(client *GRPCClient) (string, error) {
		return client.VideoGetEDID()
	})
}

func (p *NativeProxy) VideoLogStatus() (string, error) {
	return nativeProxyClientExec[string](p, func(client *GRPCClient) (string, error) {
		return client.VideoLogStatus()
	})
}

func (p *NativeProxy) VideoStop() error {
	return nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		return client.VideoStop()
	})
}

func (p *NativeProxy) VideoStart() error {
	return nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		return client.VideoStart()
	})
}

func (p *NativeProxy) DoNotUseThisIsForCrashTestingOnly() {
	_ = nativeProxyClientExecWithoutArgument(p, func(client *GRPCClient) error {
		client.DoNotUseThisIsForCrashTestingOnly()
		return nil
	})
}

func (p *NativeProxy) VideoRequestIDR() error {
	return nativeProxyClientExecWithoutArgument(p, (*GRPCClient).VideoRequestIDR)
}
