#ifndef XKVM_VENC_BENCH_COMMON_H
#define XKVM_VENC_BENCH_COMMON_H

#include <errno.h>
#include <inttypes.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <rk_mpi_mb.h>
#include <rk_mpi_sys.h>
#include <rk_mpi_venc.h>
#include "../cgo/venc_rate.h"

enum {
    WIDTH = 1920, HEIGHT = 1080, FPS = 60, GOP = 30, CHANNEL = 0
};
static const char devfreq[] = "/sys/class/devfreq/fdf40000.rkvenc/cur_freq";
static const char thermal[] = "/sys/class/thermal/thermal_zone0/temp";

static void check(int rc, const char *what)
{
    if (rc) {
        fprintf(stderr, "VENC test: %s failed: %#x\n", what, rc);
        exit(1);
    }
}
#define CHECK(call) check((call), #call)

static int read_number(const char *path)
{
    FILE *fp = fopen(path, "r");
    int value;
    if (!fp || fscanf(fp, "%d", &value) != 1) {
        fprintf(stderr, "Cannot read %s\n", path);
        exit(1);
    }
    fclose(fp);
    return value;
}

static uint64_t now_us(void)
{
    struct timespec t;
    CHECK(clock_gettime(CLOCK_MONOTONIC, &t));
    return (uint64_t)t.tv_sec * 1000000 + t.tv_nsec / 1000;
}

// Pre-render 16x16 cells with a five-by-seven font, binary luma and neutral
// chroma. Both benchmarks exclude pattern generation from the timed loop.
static inline void draw(uint8_t *dst, int pattern)
{
    static const uint8_t digits[][7] = {
        {14,17,19,21,25,17,14}, {4,12,4,4,4,4,14}, {14,17,1,2,4,8,31},
        {30,1,1,14,1,1,30}, {2,6,10,18,31,2,2}, {31,16,16,30,1,1,30},
        {6,8,16,30,17,17,14}, {31,1,2,4,8,8,8}, {14,17,17,14,17,17,14},
        {14,17,17,15,1,2,12},
    };
    for (int y = 0; y < HEIGHT; y++) {
        for (int x = 0; x < WIDTH; x += 16) {
            unsigned row = y / 16, col = x / 16;
            unsigned cell = (row * 439 + col * 79) * 2654435761u;
            unsigned offset = (pattern + (cell & 7)) / 8;
            unsigned digit = ((cell >> 16) + offset * 3) % 10;
            unsigned line = (y % 16) / 2;
            unsigned bits = line < 7 && (pattern || col < 65) ? digits[digit][line] : 0;
            for (int px = 0; px < 16; ++px) {
                *dst++ = 128;
                *dst++ = (bits & (1u << (px / 2))) ? 225 : 16;
            }
        }
    }
}

static void configure_channel(int ch, bool hevc, int retries, unsigned height, unsigned kbps)
{
    VENC_CHN_ATTR_S attr = {0};
    attr.stVencAttr = (VENC_ATTR_S){
        .enType = hevc ? RK_VIDEO_ID_HEVC : RK_VIDEO_ID_AVC,
        .enPixelFormat = RK_FMT_YUV422_UYVY,
        .u32Profile = hevc ? H265E_PROFILE_MAIN : H264E_PROFILE_HIGH,
        .u32PicWidth = WIDTH, .u32PicHeight = height,
        .u32VirWidth = WIDTH, .u32VirHeight = height,
        .u32StreamBufCnt = 3, .u32BufSize = WIDTH * height * 2,
    };
    venc_rate_control(&attr.stRcAttr, hevc, false, FPS, GOP, kbps);
    CHECK(RK_MPI_VENC_CreateChn(ch, &attr));
    VENC_CHN_PARAM_S channel = {0};
    CHECK(RK_MPI_VENC_GetChnParam(ch, &channel));
    channel.stFrameRate = venc_channel_rate(FPS);
    CHECK(RK_MPI_VENC_SetChnParam(ch, &channel));

    VENC_RC_PARAM_S rc = {0};
    CHECK(RK_MPI_VENC_GetRcParam(ch, &rc));
    if (hevc)
        rc.stParamH265.s32MaxReEncodeTimes = retries;
    else
        rc.stParamH264.s32MaxReEncodeTimes = retries;
    CHECK(RK_MPI_VENC_SetRcParam(ch, &rc));
    VENC_RECV_PIC_PARAM_S recv = { .s32RecvPicNum = -1 };
    CHECK(RK_MPI_VENC_StartRecvFrame(ch, &recv));
    VENC_RC_PARAM_S actual = {0};
    CHECK(RK_MPI_VENC_GetRcParam(ch, &actual));
    int limit = hevc ? actual.stParamH265.s32MaxReEncodeTimes : actual.stParamH264.s32MaxReEncodeTimes;
    if (limit != retries) {
        fprintf(stderr, "Requested max_reencode=%d, Rockit returned %d\n", retries, limit);
        exit(1);
    }
}

static inline void configure(bool hevc, int retries)
{
    configure_channel(CHANNEL, hevc, retries, HEIGHT, 5000);
}

#endif
