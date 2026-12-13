#ifndef XKVM_VENC_RATE_H
#define XKVM_VENC_RATE_H

#include <stdbool.h>
#include <time.h>
#include <linux/videodev2.h>
#include <rk_comm_venc.h>

static inline double hdmi_frame_rate(const struct v4l2_bt_timings *bt)
{
    const double pixels = (double)V4L2_DV_BT_FRAME_WIDTH(bt) * V4L2_DV_BT_FRAME_HEIGHT(bt);
    return pixels > 0 ? bt->pixelclock / pixels : 0;
}

// Rockit's VENC_FRAME_RATE_S limits both numerator and denominator to 240.
// Use nominal rates (e.g. 59.94 -> 60) for the bit budget only. The input
// and output rates match; actual capture timestamps still drive RTP.
static inline RK_U32 venc_nominal_fps(double fps)
{
    return fps >= 1 && fps < 240.5 ? (RK_U32)(fps + 0.5) : 60;
}

static inline VENC_FRAME_RATE_S venc_channel_rate(RK_U32 fps)
{
    return (VENC_FRAME_RATE_S){
        .bEnable = RK_TRUE,
        .s32SrcFrmRateNum = fps, .s32SrcFrmRateDen = 1,
        .s32DstFrmRateNum = fps, .s32DstFrmRateDen = 1,
    };
}

// The bundled SDK aliases the H.265 CBR/VBR structs to their H.264 counterparts.
static inline void venc_rate_control(VENC_RC_ATTR_S *rc, bool hevc, bool cbr,
                                     RK_U32 fps, RK_U32 gop, RK_U32 limit)
{
    if (cbr) {
        rc->enRcMode = hevc ? VENC_RC_MODE_H265CBR : VENC_RC_MODE_H264CBR;
        VENC_H264_CBR_S *rate = hevc ? &rc->stH265Cbr : &rc->stH264Cbr;
        *rate = (VENC_H264_CBR_S){
            .u32SrcFrameRateNum = fps, .u32SrcFrameRateDen = 1,
            .fr32DstFrameRateNum = fps, .fr32DstFrameRateDen = 1,
            .u32Gop = gop, .u32StatTime = 1, .u32BitRate = limit,
        };
    } else {
        rc->enRcMode = hevc ? VENC_RC_MODE_H265VBR : VENC_RC_MODE_H264VBR;
        VENC_H264_VBR_S *rate = hevc ? &rc->stH265Vbr : &rc->stH264Vbr;
        *rate = (VENC_H264_VBR_S){
            .u32SrcFrameRateNum = fps, .u32SrcFrameRateDen = 1,
            .fr32DstFrameRateNum = fps, .fr32DstFrameRateDen = 1,
            .u32Gop = gop, .u32StatTime = 1, .u32BitRate = limit / 2,
            .u32MinBitRate = limit / 4, .u32MaxBitRate = limit,
        };
    }
}

#endif
