package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/134ARG/xkvm/internal/videostream"
	"golang.org/x/sys/unix"
)

const (
	controlFD      = 3 // exec.Cmd.ExtraFiles starts at 3
	videoFD        = 4
	startTimeout   = 10 * time.Second
	commandTimeout = 5 * time.Second
	idrTimeout     = 150 * time.Millisecond
)

// Both ends run the same executable. There is at most one outstanding
// request per child. State snapshots are unsolicited; IDR is one-way.
type command struct {
	Op                        string
	Bitrate, GOP, MaxReencode int32
	CBR                       bool
	Codec                     int32
	EDID                      string `json:",omitempty"`
}

type reply struct {
	Ready bool        `json:",omitempty"`
	State *VideoState `json:",omitempty"`
	Value string      `json:",omitempty"`
	Error string      `json:",omitempty"`
}

func socketPair(name string) (net.Conn, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	parent := os.NewFile(uintptr(fds[0]), name)
	defer parent.Close()
	child := os.NewFile(uintptr(fds[1]), name)
	conn, err := net.FileConn(parent)
	if err != nil {
		_ = child.Close()
		return nil, nil, err
	}
	return conn, child, nil
}

func inheritedSocket(fd uintptr, name string) (net.Conn, error) {
	file := os.NewFile(fd, name)
	defer file.Close()
	return net.FileConn(file)
}

// Each mailbox has a single producer. A slow state observer must never
// block command replies or a C thread reporting a format change.
func publishState(ch chan VideoState, state VideoState) {
	select {
	case ch <- state:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	ch <- state
}

type nativeChild struct {
	ctx     context.Context
	stop    context.CancelFunc
	control net.Conn
	slot    chan struct{}
	replies chan reply
	states  chan VideoState
	exit    chan error
	pid     int
	started time.Time
}

func (c *nativeChild) readControl() {
	defer c.stop()
	dec := json.NewDecoder(c.control)
	for {
		var r reply
		if err := dec.Decode(&r); err != nil {
			return
		}
		if r.State != nil {
			publishState(c.states, *r.State)
			if !r.Ready {
				continue
			}
		}
		select {
		case c.replies <- r:
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *nativeChild) call(cmd command, timeout time.Duration) (string, error) {
	if c == nil {
		return "", errors.New("native video unavailable")
	}
	// A request that times out waiting for the slot has sent nothing.
	// Only a timeout after transmission invalidates the reply stream.
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case c.slot <- struct{}{}:
		defer func() { <-c.slot }()
	case <-c.ctx.Done():
		return "", c.ctx.Err()
	case <-timer.C:
		return "", fmt.Errorf("native busy: %s: %w", cmd.Op, context.DeadlineExceeded)
	}
	if err := c.ctx.Err(); err != nil {
		return "", err
	}

	if err := c.control.SetWriteDeadline(deadline); err != nil {
		c.stop()
		return "", err
	}
	if err := json.NewEncoder(c.control).Encode(cmd); err != nil {
		c.stop()
		return "", err
	}
	if cmd.Op == "idr" {
		return "", nil
	}
	select {
	case <-c.ctx.Done():
		return "", c.ctx.Err()
	case <-timer.C:
		c.stop()
		nativeLogger.Error().Int("pid", c.pid).Str("op", cmd.Op).Msg("native command timed out, retiring child")
		return "", fmt.Errorf("native %s timed out: %w", cmd.Op, context.DeadlineExceeded)
	case r := <-c.replies:
		if r.Error != "" {
			return "", errors.New(r.Error)
		}
		if r.Ready != (cmd.Op == "init") {
			c.stop()
			return "", fmt.Errorf("unexpected native reply to %s", cmd.Op)
		}
		return r.Value, nil
	}
}

func (p *NativeProxy) send(cmd command) error {
	_, err := p.child.Load().call(cmd, commandTimeout)
	return err
}

func rateCommand(v videostream.Tuning) command {
	return command{Op: "rate", Bitrate: v.BitrateKbps, CBR: v.RateControl == "cbr", GOP: v.GOP, MaxReencode: v.MaxReencode}
}

func (p *NativeProxy) VideoSetRateControl(v videostream.Tuning) error {
	return p.send(rateCommand(v))
}

// Bind the whole setup to one child. If it cannot serve the negotiated
// stream, retire it so the monitor retries without dropping the peer.
func (p *NativeProxy) ConfigureStream(v videostream.Tuning, codec int32, start bool) error {
	c := p.child.Load()
	if c == nil {
		return errors.New("native video unavailable")
	}
	_, err := c.call(rateCommand(v), commandTimeout)
	if err == nil {
		_, err = c.call(command{Op: "codec", Codec: codec}, commandTimeout)
	}
	if err == nil && start {
		_, err = c.call(command{Op: "start"}, commandTimeout)
	}
	if err != nil {
		c.stop()
	}
	return err
}

func (p *NativeProxy) VideoSetEDID(edid string) error {
	return p.send(command{Op: "setEDID", EDID: edid})
}

func (p *NativeProxy) VideoGetEDID() (string, error) {
	return p.child.Load().call(command{Op: "getEDID"}, commandTimeout)
}

func (p *NativeProxy) VideoLogStatus() (string, error) {
	return p.child.Load().call(command{Op: "status"}, commandTimeout)
}

func (p *NativeProxy) VideoStop() error { return p.send(command{Op: "stop"}) }

func (p *NativeProxy) VideoRequestIDR() error {
	_, err := p.child.Load().call(command{Op: "idr"}, idrTimeout)
	return err
}
