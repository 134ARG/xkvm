// Standalone timing probe. Only this executable links the two wrappers.
// Never read, save or transmit the video payload.
#include <inttypes.h>
#include <time.h>
#include <linux/videodev2.h>
#include <stdarg.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>
#include <rk_mpi_venc.h>
#include "../cgo/ctrl.h"

enum { WARMUP = 60, SAMPLES = 600, TOTAL = WARMUP + SAMPLES };

typedef struct {
    uint32_t seq, index, flags;
    uint64_t capture, dequeued, pts, enter, returned, queued;
} sample_t;

// Only the production capture thread touches these until xkvm_video_stop joins it.
static sample_t samples[TOTAL];
static unsigned count, starts;
static sample_t *current;
static atomic_bool finished;
static atomic_uint outputs;

static uint64_t now_us(void)
{
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000000 + t.tv_nsec / 1000;
}

int __real_ioctl(int fd, unsigned long request, ...);
int __wrap_ioctl(int fd, unsigned long request, ...)
{
    // Only video.c is exercised here; its ioctl calls pass a pointer.
    if (request == VIDIOC_LOG_STATUS)
        return __real_ioctl(fd, request);
    va_list args;
    va_start(args, request);
    void *arg = va_arg(args, void *);
    va_end(args);
    int rc = __real_ioctl(fd, request, arg);
    if (rc != 0)
        return rc;

    if (request == VIDIOC_STREAMON) {
        starts++;
    } else if (request == VIDIOC_DQBUF && count < TOTAL) {
        uint64_t stamp = now_us();
        const struct v4l2_buffer *buf = arg;
        current = &samples[count++];
        current->dequeued = stamp;
        current->seq = buf->sequence;
        current->index = buf->index;
        current->flags = buf->flags;
        current->capture = (uint64_t)buf->timestamp.tv_sec * 1000000 + buf->timestamp.tv_usec;
    } else if (request == VIDIOC_QBUF && current) {
        current->queued = now_us();
        current = NULL;
        if (count == TOTAL)
            atomic_store(&finished, true);
    }
    return rc;
}

RK_S32 __real_RK_MPI_VENC_SendFrame(VENC_CHN, const VIDEO_FRAME_INFO_S *, RK_S32);
RK_S32 __wrap_RK_MPI_VENC_SendFrame(VENC_CHN ch, const VIDEO_FRAME_INFO_S *frame, RK_S32 ms)
{
    if (current && !current->enter) {
        current->pts = frame->stVFrame.u64PTS;
        current->enter = now_us();
    }
    RK_S32 rc = __real_RK_MPI_VENC_SendFrame(ch, frame, ms);
    if (current && rc == RK_SUCCESS)
        current->returned = now_us(); // Includes retry time, if any.
    return rc;
}

static void discard(const uint8_t *data, ssize_t len, const xkvm_frame_timing_t *timing)
{
    (void)data;
    (void)len;
    (void)timing;
    atomic_fetch_add(&outputs, 1);
}

static int compare(const void *a, const void *b)
{
    uint64_t x = *(const uint64_t *)a, y = *(const uint64_t *)b;
    return (x > y) - (x < y);
}

static int summarize(void)
{
    if (starts != 1 || count != TOTAL || !finished || outputs < SAMPLES) {
        fprintf(stderr, "Incomplete run: streams=%u inputs=%u outputs=%u\n", starts, count, outputs);
        return 1;
    }
    static const char *labels[] = {
        "timestamp -> DQBUF", "DQBUF -> PTS", "DQBUF -> SendFrame",
        "SendFrame call", "return -> QBUF", "slot DQ -> DQ", "slot Q -> DQ",
    };
    enum { N = sizeof(labels) / sizeof(*labels) };
    uint64_t values[N][SAMPLES], last_dq[VIDEO_MAX_FRAME] = {0}, last_q[VIDEO_MAX_FRAME] = {0};
    unsigned gaps = 0, used = 0;
    for (unsigned i = 0; i < count; i++) {
        const sample_t *s = &samples[i];
        unsigned b = s->index;
        if (b >= VIDEO_MAX_FRAME || (s->flags & V4L2_BUF_FLAG_ERROR) ||
            (s->flags & V4L2_BUF_FLAG_TIMESTAMP_MASK) != V4L2_BUF_FLAG_TIMESTAMP_MONOTONIC ||
            !s->capture || s->capture > s->dequeued || s->dequeued > s->pts ||
            s->pts > s->enter || s->enter > s->returned || s->returned > s->queued) {
            fprintf(stderr, "Invalid sample %u (flags=%#x)\n", i, s->flags);
            return 1;
        }
        if (!last_dq[b])
            used++;
        if (i >= WARMUP) {
            unsigned j = i - WARMUP;
            uint32_t step = s->seq - samples[i-1].seq;
            if (!step || step > INT32_MAX || !last_q[b] || last_q[b] > s->dequeued) {
                fprintf(stderr, "Invalid sequence or slot at sample %u\n", i);
                return 1;
            }
            gaps += step - 1;
            values[0][j] = s->dequeued - s->capture;
            values[1][j] = s->pts - s->dequeued;
            values[2][j] = s->enter - s->dequeued;
            values[3][j] = s->returned - s->enter;
            values[4][j] = s->queued - s->returned;
            values[5][j] = s->dequeued - last_dq[b];
            values[6][j] = s->dequeued - last_q[b];
        }
        last_dq[b] = s->dequeued;
        last_q[b] = s->queued;
    }
    fprintf(stderr, "frames=%d slots=%u missing_seq=%u flags=%#x\n", SAMPLES, used, gaps, samples[WARMUP].flags);
    fprintf(stderr, "%-21s %10s %8s %8s\n", "microseconds", "mean", "p95", "max");
    for (unsigned i = 0; i < N; i++) {
        uint64_t total = 0;
        for (unsigned j = 0; j < SAMPLES; j++)
            total += values[i][j];
        qsort(values[i], SAMPLES, sizeof(uint64_t), compare);
        fprintf(stderr, "%-21s %10.2f %8" PRIu64 " %8" PRIu64 "\n", labels[i],
                (double)total / SAMPLES, values[i][(95*SAMPLES-1)/100], values[i][SAMPLES-1]);
    }
    return 0;
}

int main(void)
{
    FILE *isp = fopen("/proc/rkisp-vir0", "r");
    if (!isp) {
        perror("/proc/rkisp-vir0");
        return 1;
    }
    char line[512];
    while (fgets(line, sizeof(line), isp)) {
        if (strstr(line, "rkisp_mainpath")) {
            fprintf(stderr, "Capture already active; disconnect viewer first.\n");
            fclose(isp);
            return 1;
        }
    }
    if (ferror(isp)) {
        perror("reading RKISP status");
        fclose(isp);
        return 1;
    }
    fclose(isp);
    xkvm_set_video_handler(discard);
    xkvm_video_set_encoder(1);
    if (xkvm_video_init(5000) != 0) {
        fprintf(stderr, "Video init failed; check device access.\n");
        return 1;
    }
    xkvm_video_start();
    for (int i = 0; i < 3000 && !finished; i++)
        usleep(10000);
    xkvm_video_stop();
    xkvm_video_shutdown();
    return summarize();
}
