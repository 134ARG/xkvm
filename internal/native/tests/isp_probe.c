// RKISP v2.1 UYVY: test RAWAF status via the public V4L2 metadata queues.
// Never map the picture buffers. No wait_line, direct register writes or VENC.
#include <stdbool.h>
#include <fcntl.h>
#include <linux/videodev2.h>
#include <linux/rk-isp21-config.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>

enum { BUFS = 4, WARM = 12, N = 60 };
typedef struct {
    int fd, active;
    enum v4l2_buf_type type;
    unsigned count, size;
    void *mem[BUFS];
    size_t len[BUFS];
} queue;
static queue pic = {.fd = -1, .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE};
static queue statq = {.fd = -1, .type = V4L2_BUF_TYPE_META_CAPTURE};
static queue params = {.fd = -1, .type = V4L2_BUF_TYPE_META_OUTPUT};

static void check(int ok, const char *what)
{
    if (!ok) {
        fprintf(stderr, "STOP: %s\n", what);
        exit(1);
    }
}

static void control(queue *q, unsigned long cmd, void *arg, const char *what)
{
    if (ioctl(q->fd, cmd, arg) < 0) {
        fprintf(stderr, "type=%u ", q->type);
        perror(what);
        exit(1);
    }
}

static void finish(void)
{
    queue *all[] = {&pic, &statq, &params};
    for (int i = 0; i < 3; i++) {
        queue *q = all[i];
        if (q->fd < 0)
            continue;
        if (q->active && ioctl(q->fd, VIDIOC_STREAMOFF, &q->type) < 0)
            perror("STREAMOFF");
        for (unsigned j = 0; j < q->count; j++)
            if (q->mem[j] && q->mem[j] != MAP_FAILED)
                munmap(q->mem[j], q->len[j]);
        close(q->fd);
    }
}

static void bufop(queue *q, unsigned long cmd, unsigned i, struct v4l2_buffer *b)
{
    struct v4l2_plane plane = {0};
    *b = (struct v4l2_buffer){.index = i, .type = q->type, .memory = V4L2_MEMORY_MMAP};
    if (q == &pic) {
        b->length = 1;
        b->m.planes = &plane;
    } else if (q == &params && cmd == VIDIOC_QBUF) {
        b->bytesused = q->size;
    }
    if (cmd == VIDIOC_DQBUF) {
        struct pollfd p = {.fd = q->fd, .events = q == &params ? POLLOUT : POLLIN};
        check(poll(&p, 1, 1500) == 1, "timeout waiting for V4L2 buffer");
    }
    control(q, cmd, b, cmd == VIDIOC_DQBUF ? "DQBUF" : cmd == VIDIOC_QBUF ? "QBUF" : "QUERYBUF");
    check(b->index < q->count && !(b->flags & V4L2_BUF_FLAG_ERROR), "buffer error");
    if (cmd == VIDIOC_DQBUF && q == &statq)
        check(b->bytesused >= sizeof(struct rkisp_isp21_stat_buffer), "short statistics payload");
    if (q == &pic)
        b->m.planes = NULL;
}

static void prepare(queue *q, const char *path, const char *name)
{
    q->fd = open(path, O_RDWR | O_NONBLOCK | O_CLOEXEC);
    if (q->fd < 0) {
        perror(path);
        exit(1);
    }
    struct v4l2_capability cap = {0};
    control(q, VIDIOC_QUERYCAP, &cap, "QUERYCAP");
    check(!strcmp((char *)cap.card, name), "unexpected V4L2 device");
    struct v4l2_format f = {.type = q->type};
    control(q, VIDIOC_G_FMT, &f, "G_FMT");
    if (q == &pic) {
        printf("current format %ux%u pix=%#x planes=%u\n", f.fmt.pix_mp.width, f.fmt.pix_mp.height,
               f.fmt.pix_mp.pixelformat, f.fmt.pix_mp.num_planes);
        check(f.fmt.pix_mp.width == 1920 && f.fmt.pix_mp.height == 1080 &&
                  f.fmt.pix_mp.pixelformat == V4L2_PIX_FMT_UYVY && f.fmt.pix_mp.num_planes == 1,
              "expected configured UYVY 1080p single plane");
    } else {
        check(f.fmt.meta.dataformat ==
                  (q == &params ? V4L2_META_FMT_RK_ISP1_PARAMS : V4L2_META_FMT_RK_ISP1_STAT_3A),
              "unexpected metadata format");
        q->size = f.fmt.meta.buffersize;
        // The v21 driver reports v2x sizes, but uses v21 structures.
        unsigned expected =
            q == &params ? sizeof(struct isp2x_isp_params_cfg) : sizeof(struct rkisp_isp2x_stat_buffer);
        printf("%s size=%u expected=%u\n", name, q->size, expected);
        check(q->size == expected, "unexpected RKISP ABI");
    }
    struct v4l2_requestbuffers req = {
        .type = q->type, .memory = V4L2_MEMORY_MMAP, .count = q == &pic ? 3 : BUFS};
    control(q, VIDIOC_REQBUFS, &req, "REQBUFS");
    check(req.count >= 2 && req.count <= BUFS, "unexpected buffer count");
    q->count = req.count;
    for (unsigned i = 0; i < q->count; i++) {
        struct v4l2_buffer b;
        if (q != &pic) {
            bufop(q, VIDIOC_QUERYBUF, i, &b);
            check(b.length >= q->size, "short metadata buffer");
            q->len[i] = b.length;
            q->mem[i] = mmap(NULL, b.length, PROT_READ | PROT_WRITE, MAP_SHARED, q->fd, b.m.offset);
            if (q->mem[i] == MAP_FAILED) {
                perror("mmap");
                exit(1);
            }
        }
        if (q != &params)
            bufop(q, VIDIOC_QBUF, i, &b);
    }
}

static void start(queue *q)
{
    control(q, VIDIOC_STREAMON, &q->type, "STREAMON");
    q->active = 1;
}

static void configure(int row, unsigned id)
{
    // After start the driver applies a lone past-due request on the next
    // frame boundary. Use a distinct ID to verify each phase in stats.
    struct isp21_isp_params_cfg cfg = {0};
    cfg.frame_id = id;
    cfg.module_cfg_update = cfg.module_en_update = ISP2X_MODULE_RAWAF;
    if (row >= 0)
        cfg.module_ens = ISP2X_MODULE_RAWAF;
    struct isp2x_rawaf_meas_cfg *af = &cfg.meas.rawaf;
    // Non-HDR channel 0. Window dimensions must be divisible by 15.
    af->num_afm_win = 1;
    af->win[0] = (struct isp2x_window){.h_offs = 6, .v_offs = 6, .h_size = 1905, .v_size = 1065};
    if (row > 0) {
        af->line_en[0] = 1;
        af->line_num[0] = row;
    }
    // Only the prefix through the RAWAF config is needed.
    memset(params.mem[0], 0, params.len[0]);
    memcpy(params.mem[0], &cfg, params.size < sizeof(cfg) ? params.size : sizeof(cfg));
    struct v4l2_buffer b;
    bufop(&params, VIDIOC_QBUF, 0, &b);
}

static unsigned status(bool streaming, bool expect_af)
{
    FILE *f = fopen("/proc/rkisp-vir0", "r");
    check(f != NULL, "no rkisp-vir0");
    char line[512];
    bool v21 = false, output = false, input = false, af_ok = false;
    unsigned irqs = 0;
    bool have_irqs = false;
    while (fgets(line, sizeof(line), f)) {
        if (!strncmp(line, "Interrupt", 9))
            have_irqs = sscanf(line, "Interrupt Cnt:%u", &irqs) == 1;
        if (strstr(line, "ISP:0x50 Version:v02.06.01"))
            v21 = true;
        if (!strncmp(line, "Input", 5) && strstr(line, "Format:UYVY8_2X8 Size:1920x1080@60fps"))
            input = true;
        if (!strncmp(line, "Output", 6))
            output = true;
        if (!strncmp(line, "RAWAF", 5) && strstr(line, expect_af ? "ON(" : "OFF("))
            af_ok = true;
        if (!strncmp(line, "RAWAF", 5) || !strncmp(line, "Interrupt", 9) || !strncmp(line, "Output", 6))
            fputs(line, stdout);
    }
    check(!ferror(f) && have_irqs, "cannot read RKISP interrupt counter");
    fclose(f);
    check(v21 && input, "requires ISP 2.1, UYVY 1080p60");
    check(output == streaming, streaming ? "stream stopped" : "capture busy; disconnect viewers first");
    if (streaming)
        check(af_ok, "RAWAF switch did not take effect");
    return irqs;
}

static void require_zero(const char *path)
{
    unsigned value = 1;
    FILE *f = fopen(path, "r");
    check(f && fscanf(f, "%u", &value) == 1 && !value, path);
    fclose(f);
}

static uint64_t timestamp(const struct v4l2_buffer *b)
{
    return (uint64_t)b->timestamp.tv_sec * 1000000 + b->timestamp.tv_usec;
}

int main(void)
{
    setbuf(stdout, NULL);
    status(false, false);
    require_zero("/sys/module/video_rkisp/parameters/wait_line");
    require_zero("/sys/module/video_rkisp/parameters/wrap_line");
    atexit(finish);
    prepare(&pic, "/dev/video0", "rkisp_mainpath");
    prepare(&statq, "/dev/video8", "rkisp-statistics");
    prepare(&params, "/dev/video9", "rkisp-input-params");
    const int rows[] = {-1, 0, 8, 12, -1};
    unsigned prev = 0;
    bool complete = true;
    for (unsigned stage = 0; stage < sizeof(rows) / sizeof(*rows); stage++) {
        printf("stage=%u rawaf=%d threshold=%d/15\n", stage, rows[stage] >= 0,
               rows[stage] > 0 ? rows[stage] : 0);
        configure(rows[stage], stage);
        if (!stage) {
            start(&params);
            start(&statq);
            start(&pic);
        }
        unsigned matches = 0, events = 0, line0 = 0, valid = 0, dropped = 0, state = 0;
        unsigned irqs = 0;
        uint64_t elapsed = 0, sof_to_dq = 0;
        for (int j = 0; j < WARM + N; j++) {
            struct v4l2_buffer vb, sb, tmp;
            bufop(&pic, VIDIOC_DQBUF, 0, &vb);
            struct timespec t;
            clock_gettime(CLOCK_MONOTONIC, &t);
            uint64_t dq = (uint64_t)t.tv_sec * 1000000 + t.tv_nsec / 1000;
            bufop(&pic, VIDIOC_QBUF, vb.index, &tmp);
            bufop(&statq, VIDIOC_DQBUF, 0, &sb);
            if (j >= WARM) {
                const struct rkisp_isp21_stat_buffer *m = statq.mem[sb.index];
                if (m->params_id == stage) {
                    valid++;
                    if (m->meas_type & ISP2X_STAT_RAWAF) {
                        events++;
                        state |= m->params.rawaf.int_state;
                        if (m->params.rawaf.int_state & 1)
                            line0++;
                    }
                }
                if (vb.sequence != prev + 1)
                    dropped++;
                // The v21 statistics buffer is timestamped in the frame-end
                // handler, NOT at the programmed line threshold.
                uint64_t sof = timestamp(&vb);
                if (m->frame_id == vb.sequence && sof && timestamp(&sb) >= sof && dq >= sof) {
                    elapsed += timestamp(&sb) - sof;
                    sof_to_dq += dq - sof;
                    matches++;
                }
            }
            prev = vb.sequence;
            bufop(&statq, VIDIOC_QBUF, sb.index, &tmp);
            if (j == WARM - 1) {
                bufop(&params, VIDIOC_DQBUF, 0, &tmp);
                irqs = status(true, rows[stage] >= 0);
            }
        }
        if (valid != N || dropped || matches != N)
            complete = false;
        unsigned delta = status(true, rows[stage] >= 0) - irqs;
        printf("samples=%d applied=%u rawaf_stats=%u gaps=%u paired=%u isp_irq_delta=%u",
               N, valid, events, dropped, matches, delta);
        if (events)
            printf(" int_state_or=%#x line0=%u", state, line0);
        else
            printf(" int_state_or=n/a line0=n/a");
        if (matches)
            printf(" sof_to_stats_us=%.1f sof_to_dq_us=%.1f", (double)elapsed / matches,
                   (double)sof_to_dq / matches);
        putchar('\n');
    }
    check(complete, "incomplete phase; check applied, gaps and paired counts");
    puts("complete");
    return 0;
}
