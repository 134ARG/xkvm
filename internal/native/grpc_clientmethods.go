package native

import (
	"context"

	pb "github.com/134ARG/xkvm/internal/native/proto"
)

// Below are generated methods, do not edit manually

// Video methods
func (c *GRPCClient) VideoSetSleepMode(enabled bool) error {
	_, err := c.client.VideoSetSleepMode(context.Background(), &pb.VideoSetSleepModeRequest{Enabled: enabled})
	return err
}

func (c *GRPCClient) VideoGetSleepMode() (bool, error) {
	resp, err := c.client.VideoGetSleepMode(context.Background(), &pb.Empty{})
	if err != nil {
		return false, err
	}
	return resp.Enabled, nil
}

func (c *GRPCClient) VideoSleepModeSupported() bool {
	resp, err := c.client.VideoSleepModeSupported(context.Background(), &pb.Empty{})
	if err != nil {
		return false
	}
	return resp.Supported
}

func (c *GRPCClient) VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
	_, err := c.client.VideoSetRateControl(context.Background(), &pb.VideoSetRateControlRequest{BitrateKbps: bitrateKbps, Cbr: cbr, Gop: gop, MaxReencode: maxReencode})
	return err
}

func (c *GRPCClient) VideoGetBitrateKbps() (int32, error) {
	resp, err := c.client.VideoGetBitrateKbps(context.Background(), &pb.Empty{})
	if err != nil {
		return 0, err
	}
	return resp.BitrateKbps, nil
}

func (c *GRPCClient) VideoSetEncoder(encoder int32) error {
	_, err := c.client.VideoSetEncoder(context.Background(), &pb.VideoSetEncoderRequest{Encoder: encoder})
	return err
}

func (c *GRPCClient) VideoGetEncoder() (int32, error) {
	resp, err := c.client.VideoGetEncoder(context.Background(), &pb.Empty{})
	if err != nil {
		return 0, err
	}
	return resp.Encoder, nil
}

func (c *GRPCClient) VideoSetEDID(edid string) error {
	_, err := c.client.VideoSetEDID(context.Background(), &pb.VideoSetEDIDRequest{Edid: edid})
	return err
}

func (c *GRPCClient) VideoGetEDID() (string, error) {
	resp, err := c.client.VideoGetEDID(context.Background(), &pb.Empty{})
	if err != nil {
		return "", err
	}
	return resp.Edid, nil
}

func (c *GRPCClient) VideoLogStatus() (string, error) {
	resp, err := c.client.VideoLogStatus(context.Background(), &pb.Empty{})
	if err != nil {
		return "", err
	}
	return resp.Status, nil
}

func (c *GRPCClient) VideoStop() error {
	_, err := c.client.VideoStop(context.Background(), &pb.Empty{})
	return err
}

func (c *GRPCClient) VideoStart() error {
	_, err := c.client.VideoStart(context.Background(), &pb.Empty{})
	return err
}

func (c *GRPCClient) DoNotUseThisIsForCrashTestingOnly() {
	_, _ = c.client.DoNotUseThisIsForCrashTestingOnly(context.Background(), &pb.Empty{})
}
