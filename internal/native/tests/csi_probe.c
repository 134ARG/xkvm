// Radxa ZERO 3 / RKISP 2.1 only. Sample counters, never touch picture data.
// Offsets from drivers/media/platform/rockchip/isp/regs_v2x.h (rk2410).
#define _GNU_SOURCE
#include <endian.h>
#include <fcntl.h>
#include <linux/videodev2.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>

#define ISP "/sys/bus/platform/devices/fdff0000.rkisp/"
enum { WARMUP = 20, FRAMES = 180, PAGE_BYTES = 4096 };
static const uint64_t isp_base = 0xfdff0000ULL;

typedef struct {
    uint64_t begin, end;
    uint32_t csi, vc0, bytes, pixels, offset;
    uint32_t raw0, raw2, isp_frame, flags, debug1, out_line, fbc, switches;
} sample;

typedef struct {
    uint64_t sof, dq;
    uint32_t seq;
} frame;

static sample samples[FRAMES * 220];
static frame frames[FRAMES];
static int video = -1;
static enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
static int streaming;

static void finish(void)
{
    if (streaming && ioctl(video, VIDIOC_STREAMOFF, &type) < 0)
        perror("STREAMOFF");
    streaming = 0;
    if (video >= 0)
        close(video);
    video = -1;
}

static void check(int ok, const char *what)
{
    if (!ok) {
        fprintf(stderr, "STOP: %s\n", what);
        exit(1);
    }
}

static void must(int rc, const char *what)
{
    if (rc < 0) {
        perror(what);
        exit(1);
    }
}

static void expect(const char *path, const char *value)
{
    char buf[128];
    FILE *f = fopen(path, "r");
    check(f && fgets(buf, sizeof(buf), f) && !strcmp(buf, value), path);
    fclose(f);
}

static void status(int running)
{
    FILE *f = fopen("/proc/rkisp-vir0", "r");
    check(f != NULL, "no RKISP");
    char line[512];
    int version = 0, input = 0, output = 0, mainpath = 0;
    while (fgets(line, sizeof(line), f)) {
        if (strstr(line, "ISP:0x50 Version:v02.06.01"))
            version = 1;
        if (strstr(line, "Format:UYVY8_2X8 Size:1920x1080@60fps"))
            input = 1;
        if (!strncmp(line, "Output", 6)) {
            output++;
            if (strstr(line, "rkisp_mainpath Format:UYVY"))
                mainpath = 1;
        }
        if (!strncmp(line, "Interrupt", 9) || !strncmp(line, "Output", 6))
            fputs(line, stderr);
    }
    check(!ferror(f) && version && input, "expected RKISP 2.1 UYVY 1080p60");
    fclose(f);
    check(output == running && mainpath == running, running ? "unexpected stream" : "capture busy");
}

static void verify_board(void)
{
    status(0);
    expect(ISP "of_node/compatible", "rockchip,rk3568-rkisp");
    expect("/sys/module/video_rkisp/parameters/wait_line", "0\n");
    expect("/sys/module/video_rkisp/parameters/wrap_line", "0\n");
    uint64_t reg[2];
    FILE *f = fopen(ISP "of_node/reg", "rb");
    check(f && fread(reg, sizeof(reg), 1, f) == 1 && be64toh(reg[0]) == isp_base &&
              be64toh(reg[1]) == 0x10000 && sysconf(_SC_PAGESIZE) == PAGE_BYTES,
          "unexpected RKISP resource");
    fclose(f);
}

static uint64_t us(void)
{
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000000 + t.tv_nsec / 1000;
}

static frame dequeue(void)
{
    struct v4l2_plane plane = {0};
    struct v4l2_buffer b = {.type = type, .memory = V4L2_MEMORY_MMAP, .length = 1, .m.planes = &plane};
    must(ioctl(video, VIDIOC_DQBUF, &b), "DQBUF");
    uint64_t dq = us();
    check(!(b.flags & V4L2_BUF_FLAG_ERROR) &&
              (b.flags & V4L2_BUF_FLAG_TIMESTAMP_MASK) == V4L2_BUF_FLAG_TIMESTAMP_MONOTONIC,
          "bad frame or non-monotonic timestamp");
    frame v = {(uint64_t)b.timestamp.tv_sec * 1000000 + b.timestamp.tv_usec, dq, b.sequence};
    check(v.sof && v.sof < v.dq, "invalid SOF");
    must(ioctl(video, VIDIOC_QBUF, &b), "QBUF");
    return v;
}

static void start(void)
{
    video = open("/dev/video0", O_RDWR | O_NONBLOCK | O_CLOEXEC);
    must(video, "video0");
    struct v4l2_capability cap = {0};
    must(ioctl(video, VIDIOC_QUERYCAP, &cap), "QUERYCAP");
    check(!strcmp((char *)cap.card, "rkisp_mainpath"), "wrong camera node");
    struct v4l2_format fmt = {.type = type};
    must(ioctl(video, VIDIOC_G_FMT, &fmt), "G_FMT");
    const struct v4l2_pix_format_mplane *p = &fmt.fmt.pix_mp;
    check(p->width == 1920 && p->height == 1080 && p->num_planes == 1 &&
              p->pixelformat == V4L2_PIX_FMT_UYVY,
          "expected configured UYVY 1080p");
    fprintf(stderr, "stride=%u size=%u\n", p->plane_fmt[0].bytesperline, p->plane_fmt[0].sizeimage);
    struct v4l2_requestbuffers req = {.type = type, .memory = V4L2_MEMORY_MMAP, .count = 3};
    must(ioctl(video, VIDIOC_REQBUFS, &req), "REQBUFS");
    check(req.count == 3, "expected three capture buffers");
    for (unsigned i = 0; i < req.count; i++) {
        struct v4l2_plane plane = {0};
        struct v4l2_buffer b = {
            .type = type, .index = i, .length = 1, .m.planes = &plane, .memory = V4L2_MEMORY_MMAP};
        must(ioctl(video, VIDIOC_QBUF, &b), "initial QBUF");
    }
    must(ioctl(video, VIDIOC_STREAMON, &type), "STREAMON");
    streaming = 1;
    for (int i = 0; i < WARMUP; i++) {
        struct pollfd fd = {.fd = video, .events = POLLIN};
        check(poll(&fd, 1, 1000) == 1 && (fd.revents & POLLIN), "no HDMI frames");
        dequeue();
    }
    status(1);
    expect(ISP "power/runtime_status", "active\n");
}

int main(void)
{
    verify_board();
    atexit(finish);
    start();
    // Own STREAMON throughout. Only the ISP and MI/CSI pages, read-only;
    // avoid the error/interrupt status registers that the ISR consumes.
    int fd = open("/dev/mem", O_RDONLY | O_SYNC | O_CLOEXEC);
    must(fd, "open RKISP counters");
    void *page = mmap(NULL, 2 * PAGE_BYTES, PROT_READ, MAP_SHARED, fd, isp_base);
    if (page == MAP_FAILED) {
        perror("map RKISP counters");
        close(fd);
        return 1;
    }
    close(fd);
    volatile const uint32_t *reg = page;
    fprintf(stderr,
            "CSI2RX_CTRL2=%#x MIPI_LINECNT_mask_bit=%u ISP_OUT_V_SIZE_SHD=%u MI_MP_WR_Y_SIZE_SHD=%u\n",
            reg[0x1c08 / 4], (reg[0x1c3c / 4] >> 16) & 1, reg[0x5b8 / 4], reg[0x147c / 4]);
    uint32_t last_slot = reg[0x1478 / 4], switches = 0;
    size_t n = 0;
    const struct timespec interval = {.tv_nsec = 125000};
    struct pollfd ready = {.fd = video, .events = POLLIN};
    uint64_t last = us();
    for (unsigned i = 0; i < FRAMES;) {
        check(n < sizeof(samples) / sizeof(*samples) && us() - last < 200000, "sampling timeout");
        sample *s = &samples[n++];
        s->begin = us();
        s->csi = reg[0x1cb0 / 4];      // CSI2RX_ISP_LINECNT_RO
        s->vc0 = reg[0x1ca0 / 4];      // CSI2RX_VC0_FRAME_NUM_RO
        s->bytes = reg[0x1470 / 4];    // MI_WR_BYTE_CNT
        s->pixels = reg[0x152c / 4];   // MI_WR_PIXEL_CNT
        s->offset = reg[0x1480 / 4];   // MI_MP_WR_Y_OFFS_CNT_SHD
        s->raw0 = reg[0x1c44 / 4];     // CSI2RX_RAW0_WR_LINECNT_RO
        s->raw2 = reg[0x1c64 / 4];     // CSI2RX_RAW2_WR_LINECNT_RO
        s->isp_frame = reg[0x644 / 4]; // ISP_FRAME_COUNT
        s->flags = reg[0x5a8 / 4];     // ISP_FLAGS_SHD
        s->debug1 = reg[0x654 / 4];    // ISP_DEBUG1
        // The common stop path reads the low 14 bits as an output line,
        // but v2x labels this offset CT_OFFSET_G. Test, don't assume.
        s->out_line = reg[0x64c / 4] & 0x3fff;
        s->fbc = reg[0x18f0 / 4] & 0x3ff; // ISP_MPFBC_ENC_POS (bridge_v20.c)
        // MI_MP_WR_Y_BASE_SHD: only count changes, never export addresses.
        uint32_t slot = reg[0x1478 / 4];
        if (slot != last_slot)
            switches++;
        last_slot = slot;
        s->switches = switches;
        s->end = us();
        int rc = ppoll(&ready, 1, &interval, NULL);
        must(rc, "ppoll");
        if (rc) {
            check(ready.revents & POLLIN, "capture stopped");
            frames[i++] = dequeue();
            last = us();
        }
    }
    munmap(page, 2 * PAGE_BYTES);
    status(1);
    finish();
    fprintf(stderr, "frames=%u samples=%zu\n", FRAMES, n);
    // Pair by the actual SOF interval, not by the most recent DQBUF.
    puts("seq,sof_us,dq_us,begin_us,end_us,csi,vc0,bytes,pixels,offset,raw0,raw2,isp_frame,flags,debug1,"
         "out_line,fbc,switches");
    size_t j = 0;
    for (unsigned i = 0; i + 1 < FRAMES; i++) {
        frame f = frames[i];
        check(frames[i + 1].sof > f.sof, "invalid frame order");
        while (j < n && samples[j].begin < frames[i + 1].sof) {
            sample s = samples[j++];
            if (s.begin < f.sof || s.end >= frames[i + 1].sof)
                continue;
            printf("%u,%llu,%llu,%llu,%llu,%u,%u,%u,%u,%u,%u,%u,%u,%u,%u,%u,%u,%u\n", f.seq,
                   (unsigned long long)f.sof, (unsigned long long)f.dq, (unsigned long long)s.begin,
                   (unsigned long long)s.end, s.csi, s.vc0, s.bytes, s.pixels, s.offset, s.raw0, s.raw2,
                   s.isp_frame, s.flags, s.debug1, s.out_line, s.fbc, s.switches);
        }
    }
    return fflush(stdout) == 0 && !ferror(stdout) ? 0 : 1;
}
