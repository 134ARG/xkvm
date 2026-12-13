#ifndef XKVM_CROP_COMMON_H
#define XKVM_CROP_COMMON_H
#include <errno.h>
#include <fcntl.h>
#include <linux/videodev2.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>

enum { CAP_WIDTH = 1920, CAP_HEIGHT = 1080, SPLIT = 648, BUFS = 4 };
static enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
static volatile sig_atomic_t stopped;

typedef struct {
    int fd;
    bool allocated, running, held, changed;
    struct v4l2_format original;
    struct v4l2_selection crop;
    enum v4l2_memory memory;
    int dma_fd[BUFS];
    uint32_t stride, rows, index, seq;
    uint64_t sof, dq;
    void *ptr[BUFS];
    size_t size[BUFS];
} path_t;
static path_t mp = {.fd = -1}, sp = {.fd = -1};
// In the encoder bench each path runs on its own worker. Never tear down
// another worker's queue from a failing thread.
static _Thread_local bool in_worker;
static void fail(void)
{
    if (in_worker)
        pthread_exit(PTHREAD_CANCELED);
    exit(1);
}
static void interrupt(int sig) { stopped = sig; }
static void require(bool ok, const char *what)
{
    if (!ok || stopped) {
        fprintf(stderr, "STOP: %s (signal=%d)\n", what, stopped);
        fail();
    }
}
static void call(path_t *p, unsigned long op, void *arg, const char *what)
{
    if (ioctl(p->fd, op, arg) < 0) {
        fprintf(stderr, "%s: %s: %s\n", p == &mp ? "MP" : "SP", what, strerror(errno));
        fail();
    }
}
static bool release(path_t *p)
{
    bool ok = true;
    if (p->running && ioctl(p->fd, VIDIOC_STREAMOFF, &type) < 0) {
        perror("STREAMOFF");
        ok = false;
    }
    p->running = p->held = false;
    for (unsigned i = 0; i < BUFS; i++) {
        if (p->ptr[i] && p->ptr[i] != MAP_FAILED)
            munmap(p->ptr[i], p->size[i]);
        p->ptr[i] = NULL;
    }
    if (p->allocated) {
        struct v4l2_requestbuffers req = {.type = type, .memory = p->memory};
        if (ioctl(p->fd, VIDIOC_REQBUFS, &req) < 0) {
            perror("release queue");
            ok = false;
        }
        p->allocated = false;
    }
    return ok;
}
static bool restore_path(path_t *p)
{
    if (p->fd < 0)
        return true;
    bool ok = true;
    if (p->changed) {
        struct v4l2_format fmt = p->original;
        struct v4l2_selection sel = p->crop;
        int a = ioctl(p->fd, VIDIOC_S_FMT, &fmt);
        int b = ioctl(p->fd, VIDIOC_S_SELECTION, &sel);
        ok = !a && !b && !ioctl(p->fd, VIDIOC_G_FMT, &fmt) && !ioctl(p->fd, VIDIOC_G_SELECTION, &sel) &&
             fmt.fmt.pix_mp.width == p->original.fmt.pix_mp.width &&
             fmt.fmt.pix_mp.height == p->original.fmt.pix_mp.height &&
             fmt.fmt.pix_mp.pixelformat == p->original.fmt.pix_mp.pixelformat &&
             fmt.fmt.pix_mp.plane_fmt[0].bytesperline ==
                 p->original.fmt.pix_mp.plane_fmt[0].bytesperline &&
             !memcmp(&sel.r, &p->crop.r, sizeof(sel.r));
        fprintf(stderr, "%s restore=%s\n", p == &mp ? "MP" : "SP", ok ? "verified" : "FAILED");
        p->changed = false;
    }
    close(p->fd);
    p->fd = -1;
    return ok;
}
static bool restore(void)
{
    bool ok = release(&sp);
    if (!release(&mp))
        ok = false;
    if (!restore_path(&sp))
        ok = false;
    if (!restore_path(&mp))
        ok = false;
    return ok;
}
static void cleanup(void) { (void)restore(); }

static void status(unsigned expected)
{
    FILE *f = fopen("/proc/rkisp-vir0", "r");
    require(f != NULL, "RKISP status");
    char line[512];
    bool hw = false, input = false;
    unsigned n = 0;
    while (fgets(line, sizeof(line), f)) {
        if (strstr(line, "ISP:0x50 Version:v02.06.01"))
            hw = true;
        if (strstr(line, "Format:UYVY8_2X8 Size:1920x1080@60fps"))
            input = true;
        if (!strncmp(line, "Output", 6))
            n++;
        if (!strncmp(line, "Output", 6) || !strncmp(line, "Interrupt", 9))
            fputs(line, stderr);
    }
    require(!ferror(f) && hw && input, "requires ISP2.1 and 1080p60 UYVY input");
    fclose(f);
    require(n == expected, expected ? "missing stream" : "capture busy; disconnect viewer");
}

static void open_path(path_t *p, const char *name, const char *card)
{
    p->fd = open(name, O_RDWR | O_NONBLOCK | O_CLOEXEC);
    require(p->fd >= 0, name);
    struct v4l2_capability cap = {0};
    call(p, VIDIOC_QUERYCAP, &cap, "QUERYCAP");
    require(!strcmp((char *)cap.card, card), "wrong video node");
    p->original.type = type;
    p->crop.type = type;
    p->crop.target = V4L2_SEL_TGT_CROP;
    call(p, VIDIOC_G_FMT, &p->original, "original format");
    call(p, VIDIOC_G_SELECTION, &p->crop, "original selection");
    require(p->original.fmt.pix_mp.width && p->original.fmt.pix_mp.height && p->crop.r.width &&
                p->crop.r.height,
            "missing original settings");
}

static void verify(path_t *p, unsigned top, unsigned rows)
{
    struct v4l2_selection sel = {.type = type, .target = V4L2_SEL_TGT_CROP};
    struct v4l2_format fmt = {.type = type};
    call(p, VIDIOC_G_SELECTION, &sel, "G_SELECTION");
    call(p, VIDIOC_G_FMT, &fmt, "G_FMT");
    const struct v4l2_pix_format_mplane *v = &fmt.fmt.pix_mp;
    require(sel.r.left == 0 && sel.r.top == (int)top && sel.r.height == rows &&
                sel.r.width == CAP_WIDTH && v->width == CAP_WIDTH && v->height == rows &&
                v->pixelformat == V4L2_PIX_FMT_UYVY && v->num_planes == 1 &&
                v->plane_fmt[0].bytesperline >= CAP_WIDTH * 2,
            "unexpected crop/format");
    p->stride = v->plane_fmt[0].bytesperline;
    p->rows = rows;
}

static void enqueue(path_t *p, unsigned i)
{
    struct v4l2_plane plane = {0};
    struct v4l2_buffer b = {
        .type = type, .index = i, .memory = p->memory, .length = 1, .m.planes = &plane};
    if (p->memory == V4L2_MEMORY_DMABUF) {
        plane.m.fd = p->dma_fd[i];
        plane.length = p->size[i];
    }
    call(p, VIDIOC_QBUF, &b, "QBUF");
    p->held = false;
}
static void allocate(path_t *p, enum v4l2_memory memory)
{
    p->memory = memory;
    struct v4l2_requestbuffers req = {.count = BUFS, .type = type, .memory = p->memory};
    call(p, VIDIOC_REQBUFS, &req, "REQBUFS");
    p->allocated = true;
    require(req.count == BUFS, "buffer count");
    for (unsigned i = 0; i < BUFS; i++) {
        struct v4l2_plane plane = {0};
        struct v4l2_buffer b = {
            .type = type, .index = i, .memory = p->memory, .length = 1, .m.planes = &plane};
        call(p, VIDIOC_QUERYBUF, &b, "QUERYBUF");
        require(plane.length >= (size_t)p->rows * p->stride, "short buffer");
        p->size[i] = plane.length;
        if (memory == V4L2_MEMORY_MMAP) {
            p->ptr[i] =
                mmap(NULL, plane.length, PROT_READ | PROT_WRITE, MAP_SHARED, p->fd, plane.m.mem_offset);
            require(p->ptr[i] != MAP_FAILED, "mmap");
        } else {
            require(plane.length <= (size_t)CAP_WIDTH * 1088 * 2, "DMA slot too small");
        }
        enqueue(p, i);
    }
}
static void dequeue(path_t *p)
{
    struct v4l2_plane plane = {0};
    struct v4l2_buffer b = {.type = type, .memory = p->memory, .length = 1, .m.planes = &plane};
    call(p, VIDIOC_DQBUF, &b, "DQBUF");
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    p->dq = (uint64_t)t.tv_sec * 1000000 + t.tv_nsec / 1000;
    p->sof = (uint64_t)b.timestamp.tv_sec * 1000000 + b.timestamp.tv_usec;
    require(b.index < BUFS && !(b.flags & V4L2_BUF_FLAG_ERROR) &&
                (b.flags & V4L2_BUF_FLAG_TIMESTAMP_MASK) == V4L2_BUF_FLAG_TIMESTAMP_MONOTONIC && p->sof &&
                p->dq >= p->sof && plane.bytesused >= (size_t)p->rows * p->stride,
            "invalid buffer");
    p->held = true;
    p->seq = b.sequence;
    p->index = b.index;
}

static void set_crop(path_t *p, unsigned top, unsigned rows)
{
    struct v4l2_selection sel = {
        .type = type, .target = V4L2_SEL_TGT_CROP, .r = {0, top, CAP_WIDTH, rows}};
    struct v4l2_format fmt = {.type = type};
    fmt.fmt.pix_mp.width = CAP_WIDTH;
    fmt.fmt.pix_mp.height = rows;
    fmt.fmt.pix_mp.pixelformat = V4L2_PIX_FMT_UYVY;
    fmt.fmt.pix_mp.field = V4L2_FIELD_ANY;
    p->changed = true;
    call(p, VIDIOC_S_FMT, &fmt, "S_FMT");
    call(p, VIDIOC_S_SELECTION, &sel, "S_SELECTION");
    verify(p, top, rows);
}

static void init_capture(void)
{
    status(0);
    const char *modes[] = {"/sys/module/video_rkisp/parameters/wait_line",
                           "/sys/module/video_rkisp/parameters/wrap_line"};
    for (unsigned i = 0; i < 2; i++) {
        FILE *f = fopen(modes[i], "r");
        unsigned value;
        require(f && fscanf(f, "%u", &value) == 1 && value == 0, modes[i]);
        fclose(f);
    }
    signal(SIGINT, interrupt);
    signal(SIGTERM, interrupt);
    signal(SIGHUP, interrupt);
    atexit(cleanup);
    open_path(&mp, "/dev/video0", "rkisp_mainpath");
    open_path(&sp, "/dev/video1", "rkisp_selfpath");
}

#endif
