// Standalone RK3566 encoder benchmark. No V4L2, network, HID or saved pictures.
// Run via bench_venc.sh: fd 3 is for measurements, separate from SDK logging.
#define _POSIX_C_SOURCE 200809L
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
    WIDTH = 1920, HEIGHT = 1080, FPS = 60, GOP = 30, CHANNEL = 0,
    WARMUP = FPS, STILL = FPS * 2, MOTION = FPS * 4,
    TOTAL = WARMUP + STILL + MOTION, PATTERNS = 17
};

static const char devfreq[] = "/sys/class/devfreq/fdf40000.rkvenc/cur_freq";
static const char thermal[] = "/sys/class/thermal/thermal_zone0/temp";
static MB_BLK pictures[PATTERNS];

typedef struct {
    uint64_t pts, ready;
    uint32_t bytes, seq;
} sample_t;
static sample_t samples[TOTAL];

static void check(int rc, const char *what)
{
    if (rc) {
        fprintf(stderr, "venc_bench: %s failed: %#x\n", what, rc);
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

// 16x16 cells with a five-by-seven dot-matrix font, binary luma and neutral
// chroma. Reuse immutable DMA buffers, so generation isn't timed as encoding.
static void draw(uint8_t *dst, int pattern)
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

static void configure(bool hevc, int retries)
{
    VENC_CHN_ATTR_S attr = {0};
    attr.stVencAttr = (VENC_ATTR_S){
        .enType = hevc ? RK_VIDEO_ID_HEVC : RK_VIDEO_ID_AVC,
        .enPixelFormat = RK_FMT_YUV422_UYVY,
        .u32Profile = hevc ? H265E_PROFILE_MAIN : H264E_PROFILE_HIGH,
        .u32PicWidth = WIDTH, .u32PicHeight = HEIGHT,
        .u32VirWidth = WIDTH, .u32VirHeight = HEIGHT,
        .u32StreamBufCnt = 3, .u32BufSize = WIDTH * HEIGHT * 2,
    };
    venc_rate_control(&attr.stRcAttr, hevc, false, FPS, GOP, 5000);
    CHECK(RK_MPI_VENC_CreateChn(CHANNEL, &attr));
    VENC_CHN_PARAM_S channel = {0};
    CHECK(RK_MPI_VENC_GetChnParam(CHANNEL, &channel));
    channel.stFrameRate = venc_channel_rate(FPS);
    CHECK(RK_MPI_VENC_SetChnParam(CHANNEL, &channel));

    VENC_RC_PARAM_S rc = {0};
    CHECK(RK_MPI_VENC_GetRcParam(CHANNEL, &rc));
    if (hevc)
        rc.stParamH265.s32MaxReEncodeTimes = retries;
    else
        rc.stParamH264.s32MaxReEncodeTimes = retries;
    CHECK(RK_MPI_VENC_SetRcParam(CHANNEL, &rc));
    VENC_RECV_PIC_PARAM_S recv = { .s32RecvPicNum = -1 };
    CHECK(RK_MPI_VENC_StartRecvFrame(CHANNEL, &recv));
    VENC_RC_PARAM_S actual = {0};
    CHECK(RK_MPI_VENC_GetRcParam(CHANNEL, &actual));
    int limit = hevc ? actual.stParamH265.s32MaxReEncodeTimes : actual.stParamH264.s32MaxReEncodeTimes;
    if (limit != retries) {
        fprintf(stderr, "Requested max_reencode=%d, Rockit returned %d\n", retries, limit);
        exit(1);
    }
}

static void *collect(void *unused)
{
    (void)unused;
    for (int i = 0; i < TOTAL; ++i) {
        VENC_PACK_S pack = {0};
        VENC_STREAM_S out = { .pstPack = &pack, .u32PackCount = 1 };
        CHECK(RK_MPI_VENC_GetStream(CHANNEL, &out, 2000));
        uint64_t ready = now_us();
        samples[i] = (sample_t){pack.u64PTS, ready, pack.u32Len, out.u32Seq};
        CHECK(RK_MPI_VENC_ReleaseStream(CHANNEL, &out));
    }
    return NULL;
}

int main(int argc, char **argv)
{
    if (argc != 4 || (strcmp(argv[1], "h265") && strcmp(argv[1], "h264")) ||
        (strcmp(argv[2], "0") && strcmp(argv[2], "1"))) {
        fprintf(stderr, "Usage: venc_bench h265|h264 0|1 run_id\n");
        return 2;
    }
    int retries = atoi(argv[2]);
    FILE *csv = fdopen(3, "w");
    if (!csv) return 2;
    CHECK(RK_MPI_SYS_Init());
    MB_POOL_CONFIG_S config = {
        .u64MBSize = WIDTH * 1088 * 2, .u32MBCnt = PATTERNS,
        .enAllocType = MB_ALLOC_TYPE_DMA, .bPreAlloc = RK_TRUE,
    };
    MB_POOL pool = RK_MPI_MB_CreatePool(&config);
    if (pool == MB_INVALID_POOLID) check(-1, "CreatePool");
    for (int i = 0; i < PATTERNS; ++i) {
        pictures[i] = RK_MPI_MB_GetMB(pool, config.u64MBSize, RK_FALSE);
        if (!pictures[i]) check(-1, "GetMB");
        uint8_t *dst = RK_MPI_MB_Handle2VirAddr(pictures[i]);
        if (!dst) check(-1, "map DMA buffer");
        draw(dst, i);
        CHECK(RK_MPI_SYS_MmzFlushCache(pictures[i], RK_FALSE));
    }
    configure(!strcmp(argv[1], "h265"), retries);
    pthread_t reader;
    CHECK(pthread_create(&reader, NULL, collect, NULL));

    VIDEO_FRAME_INFO_S input = {0};
    input.stVFrame.u32Width = input.stVFrame.u32VirWidth = WIDTH;
    input.stVFrame.u32Height = input.stVFrame.u32VirHeight = HEIGHT;
    input.stVFrame.enPixelFormat = RK_FMT_YUV422_UYVY;
    input.stVFrame.enCompressMode = COMPRESS_MODE_NONE;
    uint64_t sent[TOTAL];
    int freq[TOTAL], temp[TOTAL];
    const uint64_t origin = now_us() + 20000;
    for (int i = 0; i < TOTAL; ++i) {
        if (i % 15 == 0) {
            freq[i] = read_number(devfreq);
            temp[i] = read_number(thermal);
        }
        const int motion = i - WARMUP - STILL;
        input.stVFrame.pMbBlk = pictures[motion < 0 ? 0 : 1 + motion % (PATTERNS - 1)];
        input.stVFrame.u32TimeRef = i;
        uint64_t due = origin + (uint64_t)i * 1000000 / FPS;
        struct timespec ts = { .tv_sec = due / 1000000, .tv_nsec = (due % 1000000) * 1000 };
        int rc;
        do { rc = clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &ts, NULL); } while (rc == EINTR);
        check(rc, "clock_nanosleep");
        input.stVFrame.u64PTS = sent[i] = now_us();
        CHECK(RK_MPI_VENC_SendFrame(CHANNEL, &input, 2000));
    }
    CHECK(pthread_join(reader, NULL));
    CHECK(RK_MPI_VENC_StopRecvFrame(CHANNEL));
    CHECK(RK_MPI_VENC_DestroyChn(CHANNEL));
    for (int i = 0; i < PATTERNS; ++i)
        CHECK(RK_MPI_MB_ReleaseMB(pictures[i]));
    CHECK(RK_MPI_MB_DestroyPool(pool));
    CHECK(RK_MPI_SYS_Exit());

    for (int i = WARMUP; i < TOTAL; ++i) {
        sample_t s = samples[i];
        if (s.pts != sent[i] || s.ready < s.pts || !s.bytes)
            check(-1, "output PTS or length mismatch");
        int sensor = i - i % 15;
        fprintf(csv, "%s,%s,%d,%s,%u,%" PRIu64 ",%" PRIu64 ",%u,%d,%d\n",
                argv[3], argv[1], retries, i < WARMUP + STILL ? "static" : "motion",
                s.seq, s.pts, s.ready, s.bytes, freq[sensor], temp[sensor]);
    }
    return fclose(csv) == 0 ? 0 : 1;
}
