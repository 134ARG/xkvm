// Pure SDK structure tests. No Rockit runtime, video device or root needed.
#include <assert.h>
#include "../cgo/venc_rate.h"

static void check_rate(double measured, RK_U32 expected)
{
    RK_U32 fps = venc_nominal_fps(measured);
    assert(fps == expected);
    VENC_FRAME_RATE_S channel = venc_channel_rate(fps);
    assert(channel.bEnable && channel.s32SrcFrmRateNum == (RK_S32)fps &&
           channel.s32DstFrmRateNum == (RK_S32)fps);
    assert(channel.s32SrcFrmRateDen == 1 && channel.s32DstFrmRateDen == 1);
    for (int hevc = 0; hevc < 2; ++hevc) {
        VENC_RC_ATTR_S rc = {0};
        venc_rate_control(&rc, hevc, true, fps, 60, 2500);
        assert(rc.enRcMode == (hevc ? VENC_RC_MODE_H265CBR : VENC_RC_MODE_H264CBR));
        VENC_H264_CBR_S c = hevc ? rc.stH265Cbr : rc.stH264Cbr;
        assert(c.u32SrcFrameRateNum == fps && c.fr32DstFrameRateNum == fps);
        assert(c.u32SrcFrameRateDen == 1 && c.fr32DstFrameRateDen == 1);
        assert(c.u32BitRate == 2500 && c.u32Gop == 60 && c.u32StatTime == 1);

        venc_rate_control(&rc, hevc, false, fps, 120, 5000);
        assert(rc.enRcMode == (hevc ? VENC_RC_MODE_H265VBR : VENC_RC_MODE_H264VBR));
        VENC_H264_VBR_S v = hevc ? rc.stH265Vbr : rc.stH264Vbr;
        assert(v.u32SrcFrameRateNum == fps && v.fr32DstFrameRateNum == fps);
        assert(v.u32SrcFrameRateDen == 1 && v.fr32DstFrameRateDen == 1);
        assert(v.u32BitRate == 2500 && v.u32Gop == 120 && v.u32StatTime == 1);
        assert(v.u32MinBitRate == 1250 && v.u32MaxBitRate == 5000);
    }
}

int main(void)
{
    struct v4l2_bt_timings bt = {
        .width = 1920, .hfrontporch = 88, .hsync = 44, .hbackporch = 148,
        .height = 1080, .vfrontporch = 4, .vsync = 5, .vbackporch = 36,
        .pixelclock = 148500000,
    };
    assert(hdmi_frame_rate(&bt) == 60);
    check_rate(hdmi_frame_rate(&bt), 60);
    bt.pixelclock = 148351648;
    double ntsc = hdmi_frame_rate(&bt);
    assert(ntsc > 59.939 && ntsc < 59.941);
    check_rate(ntsc, 60);
    bt.pixelclock = 74250000;
    check_rate(hdmi_frame_rate(&bt), 30);
    bt.pixelclock = 148500000;
    bt.hfrontporch = 528;
    check_rate(hdmi_frame_rate(&bt), 50);
    bt = (struct v4l2_bt_timings){0};
    assert(hdmi_frame_rate(&bt) == 0);
    check_rate(hdmi_frame_rate(&bt), 60);
    check_rate(29.97, 30);
    check_rate(23.976, 24);
    check_rate(120, 120);
    return 0;
}
