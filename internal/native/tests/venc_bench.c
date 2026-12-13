// Standalone RK3566 encoder benchmark. No V4L2, network, HID or saved pictures.
// Run via bench_venc.sh: fd 3 is for measurements, separate from SDK logging.
#define _POSIX_C_SOURCE 200809L
#include "venc_bench_common.h"

enum {
    WARMUP = FPS, STILL = FPS * 2, MOTION = FPS * 4,
    TOTAL = WARMUP + STILL + MOTION, PATTERNS = 17
};

static MB_BLK pictures[PATTERNS];

typedef struct {
    uint64_t pts, ready;
    uint32_t bytes, seq;
} sample_t;
static sample_t samples[TOTAL];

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
