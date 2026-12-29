package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/134ARG/xkvm/internal/native/proto"
	"github.com/134ARG/xkvm/internal/supervisor"
)

// GRPCClient wraps the gRPC client for the native service
type GRPCClient struct {
	ctx    context.Context
	cancel context.CancelFunc

	conn   *grpc.ClientConn
	client pb.NativeServiceClient
	logger *zerolog.Logger

	eventCh            chan *pb.Event
	onVideoStateChange func(VideoState)
}

type grpcClientOptions struct {
	SocketPath         string
	Logger             *zerolog.Logger
	OnVideoStateChange func(state VideoState)
}

// NewGRPCClient creates a new gRPC client connected to the native service
func NewGRPCClient(parent context.Context, opts grpcClientOptions) (*GRPCClient, error) {
	// Connect to the Unix domain socket
	conn, err := grpc.NewClient(
		fmt.Sprintf("unix-abstract:%v", opts.SocketPath),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to gRPC server: %w", err)
	}

	client := pb.NewNativeServiceClient(conn)

	ctx, cancel := context.WithCancel(parent)

	grpcClient := &GRPCClient{
		ctx:                ctx,
		cancel:             cancel,
		conn:               conn,
		client:             client,
		logger:             opts.Logger,
		eventCh:            make(chan *pb.Event, 100),
		onVideoStateChange: opts.OnVideoStateChange,
	}

	// Start event stream
	go grpcClient.startEventStream()

	// Start event handler to process events from the channel
	go func() {
		for {
			select {
			case event := <-grpcClient.eventCh:
				grpcClient.handleEvent(event)
			case <-ctx.Done():
				return
			}
		}
	}()

	return grpcClient, nil
}

func (c *GRPCClient) handleEventStream(stream pb.NativeService_StreamEventsClient) {
	for {
		event, err := stream.Recv()
		if err != nil {
			if c.ctx.Err() == nil && !errors.Is(err, io.EOF) {
				c.logger.Warn().Err(err).Msg("event stream error")
			}
			return
		}
		c.logger.Trace().Str("type", event.Type).Msg("received event")
		select {
		case <-c.ctx.Done():
			return
		case c.eventCh <- event:
		default:
			c.logger.Warn().Msg("event channel full, dropping event")
		}
	}
}

func (c *GRPCClient) startEventStream() {
	for c.ctx.Err() == nil {
		stream, err := c.client.StreamEvents(c.ctx, &pb.Empty{})
		delay := time.Second
		if err == nil {
			c.handleEventStream(stream)
		} else if c.ctx.Err() == nil {
			c.logger.Warn().Err(err).Msg("failed to start event stream, retrying ...")
			delay = 5 * time.Second
		}
		if !supervisor.WaitForRetry(c.ctx, delay) {
			return
		}
	}
}

// The child's handshake precedes this RPC. Let gRPC wait for the transport
// instead of polling its connection state separately from the ready check.
func (c *GRPCClient) WaitReady() error {
	ctx, cancel := context.WithTimeout(c.ctx, 60*time.Second)
	defer cancel()
	resp, err := c.client.IsReady(ctx, &pb.IsReadyRequest{}, grpc.WaitForReady(true))
	if err != nil {
		return err
	}
	if !resp.Ready {
		return fmt.Errorf("native not ready: %s", resp.Error)
	}
	return nil
}

func (c *GRPCClient) handleEvent(event *pb.Event) {
	switch event.Type {
	case "video_state_change":
		state := event.GetVideoState()
		if state == nil {
			c.logger.Warn().Msg("video state event is nil")
			return
		}
		c.onVideoStateChange(VideoState{
			Ready:          state.Ready,
			Error:          state.Error,
			Width:          int(state.Width),
			Height:         int(state.Height),
			FramePerSecond: state.FramePerSecond,
		})
	default:
		c.logger.Warn().Str("type", event.Type).Msg("unknown event type")
	}
}

// Close closes the gRPC client
func (c *GRPCClient) Close() error {
	c.cancel()
	return c.conn.Close()
}

func (c *GRPCClient) VideoRequestIDR() error {
	ctx, cancel := context.WithTimeout(c.ctx, 150*time.Millisecond)
	defer cancel()
	_, err := c.client.VideoRequestIDR(ctx, &pb.Empty{})
	return err
}
