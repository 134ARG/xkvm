package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/erikdubbelboer/gspt"
)

// RunNativeProcess runs in a dedicated process. Returning exits the process,
// even when an SDK call in the command goroutine cannot be interrupted.
func RunNativeProcess() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	control, err := inheritedSocket(controlFD, "control")
	if err != nil {
		nativeLogger.Fatal().Err(err).Msg("native control socket")
	}
	defer control.Close()
	video, err := inheritedSocket(videoFD, "video")
	if err != nil {
		nativeLogger.Fatal().Err(err).Msg("native video socket")
	}
	defer video.Close()

	if _, err := os.Stat("/etc/xkvm/.native-debug-mode"); err == nil {
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
		defer signal.Stop(hup)
		go func() { <-hup; crash() }()
	}

	gspt.SetProcTitle("xkvm: [native] initializing")
	go handleLogChan()
	go func() {
		if err := writeFrames(video); err != nil && ctx.Err() == nil {
			nativeLogger.Error().Err(err).Msg("native frame delivery stopped")
			stop()
		}
	}()
	if err := serveControl(ctx, control); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		nativeLogger.Error().Err(err).Msg("native control stopped")
	}
}

// Only this goroutine writes control messages or updates the process title.
// On startup the callback mailbox already holds any state observed during init.
func serveControl(ctx context.Context, control net.Conn) error {
	dec, enc := json.NewDecoder(control), json.NewEncoder(control)
	var init command
	if err := dec.Decode(&init); err != nil {
		return err
	}
	if init.Op != "init" {
		return errors.New("expected native init")
	}
	setUpNativeHandlers()
	if err := videoInit(init.Bitrate); err != nil {
		_ = enc.Encode(reply{Error: err.Error()})
		return err
	}
	gspt.SetProcTitle("xkvm: [native] ready")
	ready := reply{Ready: true}
	select {
	case state := <-videoStateChan:
		ready.State = &state
	default:
	}
	if err := enc.Encode(ready); err != nil {
		return err
	}

	replies := make(chan reply)
	go func() {
		defer close(replies)
		for {
			var cmd command
			if err := dec.Decode(&cmd); err != nil {
				return
			}
			if cmd.Op == "idr" {
				videoRequestIDR()
				continue
			}
			value, err := execute(cmd)
			r := reply{Value: value}
			if err != nil {
				r.Error = err.Error()
			}
			select {
			case replies <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		var r reply
		select {
		case <-ctx.Done():
			return nil
		case result, ok := <-replies:
			if !ok {
				return io.EOF
			}
			r = result
		case state := <-videoStateChan:
			r.State = &state
			gspt.SetProcTitle(fmt.Sprintf("xkvm: [native+video{%s,%dx%d,%.1ffps}]", state.Streaming, state.Width, state.Height, state.FramePerSecond))
		}
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
}

// Hardware operations are serialized here, not behind another layer of Go
// mutexes. The C lifecycle lock still coordinates the HDMI detection thread.
func execute(cmd command) (string, error) {
	switch cmd.Op {
	case "rate":
		return "", videoSetRateControl(cmd.Bitrate, cmd.CBR, cmd.GOP, cmd.MaxReencode)
	case "codec":
		return "", videoSetEncoder(cmd.Codec)
	case "setEDID":
		if cmd.EDID == "" {
			cmd.EDID = DefaultEDID
		}
		return "", videoSetEDID(cmd.EDID)
	case "getEDID":
		return videoGetEDID()
	case "status":
		return videoLogStatus(), nil
	case "start":
		return "", videoStart()
	case "stop":
		videoStop()
	default:
		return "", fmt.Errorf("unknown native command %q", cmd.Op)
	}
	return "", nil
}

func writeFrames(conn net.Conn) error {
	for frame := range videoFrameChan {
		// Never let a wedged reader pin the encoder indefinitely. A partial
		// frame cannot be dropped on a stream, so retire the whole child.
		if err := conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return err
		}
		if err := videostream.WriteFrame(conn, frame); err != nil {
			return err
		}
	}
	return nil
}
