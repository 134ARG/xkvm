// RK5-B: deliberately race the encoder against a synthetic, paced producer.
// The encoder always sees fully allocated, initialized test data, never HDMI.
// This is a measurement of marker visibility, NOT a DMA synchronization API.
#define _POSIX_C_SOURCE 200809L
#include "venc_bench_common.h"
#include <rk_mpi_mmz.h>
#include <stdatomic.h>
#include <semaphore.h>

static const int percent[] = {0, 20, 30, 35, 40, 45, 50, 55, 60, 65, 70, 75, 80, 90, 100};
enum {
    SLOTS = 3,
    PATTERNS = 16,
    STRIDE = WIDTH * 2,
    ALLOC = STRIDE * 1088,
    ACTIVE_US = 16000,
    STEP = 4,
    WARMUP = 60,
    PER = 60,
    LEVELS = sizeof(percent) / sizeof(*percent),
    TOTAL = WARMUP + PER * LEVELS
};

typedef struct {
    uint64_t start, sent, returned, complete, max_late;
    unsigned lines, at_send, at_return;
    atomic_uint written;
    int freq;
} input_t;
typedef struct {
    uint64_t pts, ready;
    unsigned bytes, seq;
} output_t;
static input_t inputs[TOTAL];
static output_t outputs[TOTAL];
static atomic_int released;
static MB_BLK slots[SLOTS];
static sem_t thresholds;
static FILE *stream;

// Three 256px strips across the raster. A frame nibble and its inverse,
// a seven-bit 16-line band index and a white reference, on every scanline.
// A slot contains frame n-3 until overwritten by frame n.
static void mark(uint8_t *p, unsigned id)
{
    static const unsigned starts[] = {0, 832, 1664};
    for (unsigned y = 0; y < HEIGHT; ++y) {
        unsigned word = id | ((id ^ 15u) << 4) | ((y / 16) << 8) | 0x8000;
        for (int strip = 0; strip < 3; ++strip) {
            uint8_t *q = p + STRIDE * y + 2 * starts[strip];
            for (int bit = 0; bit < 16; ++bit) {
                uint8_t luma = (word >> bit) & 1 ? 225 : 24;
                for (int x = 0; x < 16; ++x) {
                    *q++ = 128;
                    *q++ = luma;
                }
            }
        }
    }
}

static void *collect(void *unused)
{
    (void)unused;
    for (int i = 0; i < TOTAL; i++) {
        VENC_PACK_S pack = {0};
        VENC_STREAM_S out = {.pstPack = &pack, .u32PackCount = 1};
        CHECK(RK_MPI_VENC_GetStream(CHANNEL, &out, 2000));
        outputs[i] = (output_t){pack.u64PTS, now_us(), pack.u32Len, out.u32Seq};
        const uint8_t *p = RK_MPI_MB_Handle2VirAddr(pack.pMbBlk);
        if (!p || !pack.u32Len || (uint64_t)pack.u32Offset + pack.u32Len > RK_MPI_MB_GetSize(pack.pMbBlk))
            check(-1, "invalid VENC pack");
        if (fwrite(p + pack.u32Offset, 1, pack.u32Len, stream) != pack.u32Len)
            check(-1, "writing synthetic stream");
        CHECK(RK_MPI_VENC_ReleaseStream(CHANNEL, &out));
        atomic_store(&released, i + 1);
    }
    return NULL;
}

// The production ISP does not stop writing when Rockit paces SendFrame.
// Keep those independent and measure the actual row at both call edges.
static void *submit(void *unused)
{
    (void)unused;
    VIDEO_FRAME_INFO_S frame = {0};
    frame.stVFrame.u32Width = frame.stVFrame.u32VirWidth = WIDTH;
    frame.stVFrame.u32Height = frame.stVFrame.u32VirHeight = HEIGHT;
    frame.stVFrame.enPixelFormat = RK_FMT_YUV422_UYVY;
    frame.stVFrame.enCompressMode = COMPRESS_MODE_NONE;
    for (int i = 0; i < TOTAL; i++) {
        int rc;
        do {
            rc = sem_wait(&thresholds);
        } while (rc && errno == EINTR);
        CHECK(rc);
        input_t *r = &inputs[i];
        frame.stVFrame.pMbBlk = slots[i % SLOTS];
        frame.stVFrame.u32TimeRef = i;
        r->at_send = atomic_load(&r->written);
        frame.stVFrame.u64PTS = r->sent = now_us();
        CHECK(RK_MPI_VENC_SendFrame(CHANNEL, &frame, 1000));
        r->returned = now_us();
        r->at_return = atomic_load(&r->written);
    }
    return NULL;
}

static void wait_until(uint64_t when)
{
    // Short deadlines in a disposable benchmark only. No RT scheduling.
    while (now_us() < when) {
    }
}

int main(int argc, char **argv)
{
    if (argc != 2 || (strcmp(argv[1], "still") && strcmp(argv[1], "motion")))
        return 2;
    const bool moving = !strcmp(argv[1], "motion");
    FILE *csv = fdopen(3, "w");
    stream = fdopen(4, "wb");
    if (!csv || !stream)
        return 2;
    CHECK(RK_MPI_SYS_Init());
    uint8_t *pattern[PATTERNS];
    for (unsigned i = 0; i < PATTERNS; ++i) {
        pattern[i] = calloc(1, ALLOC);
        if (!pattern[i])
            check(-1, "allocate synthetic picture");
        draw(pattern[i], moving ? i + 1 : 0);
        mark(pattern[i], i);
    }

    uint8_t *dst[SLOTS];
    for (int i = 0; i < SLOTS; i++) {
        CHECK(RK_MPI_MMZ_Alloc(&slots[i], ALLOC, RK_MMZ_ALLOC_UNCACHEABLE));
        dst[i] = RK_MPI_MMZ_Handle2VirAddr(slots[i]);
        if (!dst[i] || RK_MPI_MMZ_GetSize(slots[i]) < ALLOC || RK_MPI_MMZ_IsCacheable(slots[i]) != 0)
            check(-1, "uncached MMZ required");
        memcpy(dst[i], pattern[PATTERNS + i - SLOTS], ALLOC);
    }
    configure(true, 0);
    pthread_t reader;
    CHECK(pthread_create(&reader, NULL, collect, NULL));
    pthread_t sender;
    CHECK(sem_init(&thresholds, 0, 0));
    CHECK(pthread_create(&sender, NULL, submit, NULL));
    uint64_t next = now_us() + 10000;
    for (int i = 0; i < TOTAL; ++i) {
        int slot = i % SLOTS;
        int pct = i < WARMUP ? 100 : percent[(i - WARMUP) / PER];
        input_t *r = &inputs[i];
        r->lines = HEIGHT * pct / 100;
        if (i % PER == 0) {
            fprintf(stderr, "%s: %d/%d, start at %u lines\n", argv[1], i, TOTAL, r->lines);
            r->freq = read_number(devfreq);
        } else
            r->freq = inputs[i - 1].freq;
        // Never recycle a slot while an earlier encoding is still outstanding.
        while (atomic_load(&released) <= i - SLOTS) {
            if (now_us() > next + 500000)
                check(-1, "slow encoder");
        }
        // Going from 100% warmup to 0% would submit two frames only
        // 0.667 ms apart and phase-lock the test to Rockit's 60 Hz pacer.
        if (i == WARMUP)
            next += 16667;
        wait_until(next);
        r->start = now_us();
        next = r->start + 16667;
        unsigned y = 0;
        for (;;) {
            if (y == r->lines)
                CHECK(sem_post(&thresholds));
            if (y == HEIGHT)
                break;
            unsigned end = y + STEP;
            if (y < r->lines && r->lines < end)
                end = r->lines;
            if (end > HEIGHT)
                end = HEIGHT;
            uint64_t due = r->start + (uint64_t)end * ACTIVE_US / HEIGHT;
            wait_until(due);
            memcpy(dst[slot] + y * STRIDE, pattern[i % PATTERNS] + y * STRIDE, (end - y) * STRIDE);
            atomic_thread_fence(memory_order_seq_cst);
            r->complete = now_us();
            if (r->complete - due > r->max_late)
                r->max_late = r->complete - due;
            atomic_store(&r->written, end);
            y = end;
        }
    }
    CHECK(pthread_join(sender, NULL));
    CHECK(sem_destroy(&thresholds));
    CHECK(pthread_join(reader, NULL));
    CHECK(RK_MPI_VENC_StopRecvFrame(CHANNEL));
    CHECK(RK_MPI_VENC_DestroyChn(CHANNEL));
    for (int i = 0; i < SLOTS; i++)
        CHECK(RK_MPI_MMZ_Free(slots[i]));
    CHECK(RK_MPI_SYS_Exit());
    for (int i = 0; i < PATTERNS; i++)
        free(pattern[i]);
    if (fclose(stream))
        check(-1, "flush bitstream");
    fprintf(csv, "frame,lines,start_us,sent_us,returned_us,complete_us,late_us,ready_us,"
                 "bytes,seq,hz,at_send,at_return\n");
    for (int i = 0; i < TOTAL; i++) {
        const input_t *r = &inputs[i];
        output_t o = outputs[i];
        if (o.pts != r->sent || o.ready < r->sent || (i && o.seq != outputs[i - 1].seq + 1))
            check(-1, "output timing or sequence mismatch");
        fprintf(csv,
                "%d,%u,%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%" PRIu64
                ",%u,%u,%d,%u,%u\n",
                i, r->lines, r->start, r->sent, r->returned, r->complete, r->max_late, o.ready, o.bytes,
                o.seq, r->freq, r->at_send, r->at_return);
    }
    fprintf(stderr, "complete %s, %d frames, SoC %d mC\n", argv[1], TOTAL, read_number(thermal));
    return fclose(csv) ? 1 : 0;
}
