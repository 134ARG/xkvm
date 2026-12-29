package native

import (
	pb "github.com/134ARG/xkvm/internal/native/proto"
)

// Below are generated methods, do not edit manually

// Video methods
func (c *GRPCClient) VideoSetRateControl(bitrateKbps int32, cbr bool, gop, maxReencode int32) error {
	_, err := c.client.VideoSetRateControl(c.ctx, &pb.VideoSetRateControlRequest{BitrateKbps: bitrateKbps, Cbr: cbr, Gop: gop, MaxReencode: maxReencode})
	return err
}

func (c *GRPCClient) VideoGetBitrateKbps() (int32, error) {
	resp, err := c.client.VideoGetBitrateKbps(c.ctx, &pb.Empty{})
	if err != nil {
		return 0, err
	}
	return resp.BitrateKbps, nil
}

func (c *GRPCClient) VideoSetEncoder(encoder int32) error {
	_, err := c.client.VideoSetEncoder(c.ctx, &pb.VideoSetEncoderRequest{Encoder: encoder})
	return err
}

func (c *GRPCClient) VideoGetEncoder() (int32, error) {
	resp, err := c.client.VideoGetEncoder(c.ctx, &pb.Empty{})
	if err != nil {
		return 0, err
	}
	return resp.Encoder, nil
}

func (c *GRPCClient) VideoSetEDID(edid string) error {
	_, err := c.client.VideoSetEDID(c.ctx, &pb.VideoSetEDIDRequest{Edid: edid})
	return err
}

func (c *GRPCClient) VideoGetEDID() (string, error) {
	resp, err := c.client.VideoGetEDID(c.ctx, &pb.Empty{})
	if err != nil {
		return "", err
	}
	return resp.Edid, nil
}

func (c *GRPCClient) VideoLogStatus() (string, error) {
	resp, err := c.client.VideoLogStatus(c.ctx, &pb.Empty{})
	if err != nil {
		return "", err
	}
	return resp.Status, nil
}

func (c *GRPCClient) VideoStop() error {
	_, err := c.client.VideoStop(c.ctx, &pb.Empty{})
	return err
}

func (c *GRPCClient) VideoStart() error {
	_, err := c.client.VideoStart(c.ctx, &pb.Empty{})
	return err
}

func (c *GRPCClient) DoNotUseThisIsForCrashTestingOnly() {
	_, _ = c.client.DoNotUseThisIsForCrashTestingOnly(c.ctx, &pb.Empty{})
}
