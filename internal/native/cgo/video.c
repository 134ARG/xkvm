#define _GNU_SOURCE
#include <unistd.h>
#include <time.h>
#include <rk_type.h>
#include <rk_mpi_venc.h>
#include <rk_mpi_sys.h>
#include <string.h>
#include <stdlib.h>
#include <stdio.h>
#include <stdbool.h>
#include <rk_mpi_mb.h>
#include <fcntl.h>
#include <linux/videodev2.h>
#include <sys/ioctl.h>
#include <errno.h>
#include <poll.h>
#include <stdatomic.h>
#include <rk_mpi_mmz.h>
#include <pthread.h>
#include "video.h"
#include "venc_rate.h"
#include "ctrl.h"
#include "log.h"

#define VIDEO_DEV "/dev/video-camera0"
#define SUB_DEV "/dev/v4l-subdev3"

#define RK_ALIGN(x, a) (((x) + (a)-1) & ~((a)-1))
#define RK_ALIGN_2(x) RK_ALIGN(x, 2)

// Use packed 4:2:2 to avoid the chroma downsampling/siting artifacts seen
// with NV12 4:2:0 on sharp desktop/video capture content.
#define RK_PIXEL_FORMAT RK_FMT_YUV422_UYVY
#define V4L2_PIXEL_FORMAT V4L2_PIX_FMT_UYVY
#define CAPTURE_BUFFER_CAPACITY ((RK_U64)1920 * 1080 * 3)

#define VENC_CHANNEL 0

static int sub_dev_fd = -1;
static MB_POOL memPool = MB_INVALID_POOLID;

static atomic_bool should_exit;
static int32_t bitrate_kbps = 5000; // Store bitrate in kbps (1000-20000)
static int32_t rk_encoder = 0; // 0=H.264, 1=H.265
static bool use_cbr;
static RK_U32 gop_frames = 30;
static int32_t reencode_limit;
static int32_t active_reencode_limit = -1;

static void *venc_read_stream(void *arg);

// The Go parent owns retries. Never leave a healthy-looking IPC server
// behind a dead worker, or call into a partially torn down SDK again.
static _Noreturn void video_fatal(const char *operation, int code)
{
    dprintf(STDERR_FILENO, "native video: %s failed (%d)\n", operation, code);
    _exit(EXIT_FAILURE);
}

static int video_ioctl(int fd, unsigned long op, void *arg)
{
    int rc;
    do {
        rc = ioctl(fd, op, arg);
    } while (rc < 0 && errno == EINTR);
    return rc;
}

static RK_U32 get_frame_buffer_size(RK_U32 width, RK_U32 height)
{
    return width * height * 2; // packed UYVY
}

static void set_vui_bt709_limited(void)
{
    RK_S32 ret;

    if (rk_encoder == 1)
    {
        VENC_H265_VUI_S vui;
        memset(&vui, 0, sizeof(vui));
        vui.stVuiVideoSignal.video_signal_type_present_flag = 1;
        vui.stVuiVideoSignal.video_format = 5; // unspecified video format
        vui.stVuiVideoSignal.video_full_range_flag = 0;
        vui.stVuiVideoSignal.colour_description_present_flag = 1;
        vui.stVuiVideoSignal.colour_primaries = 1; // BT.709
        vui.stVuiVideoSignal.transfer_characteristics = 1; // BT.709
        vui.stVuiVideoSignal.matrix_coefficients = 1; // BT.709

        ret = RK_MPI_VENC_SetH265Vui(VENC_CHANNEL, &vui);
    }
    else
    {
        VENC_H264_VUI_S vui;
        memset(&vui, 0, sizeof(vui));
        vui.stVuiVideoSignal.video_signal_type_present_flag = 1;
        vui.stVuiVideoSignal.video_format = 5; // unspecified video format
        vui.stVuiVideoSignal.video_full_range_flag = 0;
        vui.stVuiVideoSignal.colour_description_present_flag = 1;
        vui.stVuiVideoSignal.colour_primaries = 1; // BT.709
        vui.stVuiVideoSignal.transfer_characteristics = 1; // BT.709
        vui.stVuiVideoSignal.matrix_coefficients = 1; // BT.709

        ret = RK_MPI_VENC_SetH264Vui(VENC_CHANNEL, &vui);
    }

    if (ret != RK_SUCCESS)
    {
        log_warn("failed to set BT.709 limited-range VUI, ret=%#x", ret);
    }
}

static RK_U64 get_us(void)
{
    struct timespec time = {0, 0};
    clock_gettime(CLOCK_MONOTONIC, &time);
    return (RK_U64)time.tv_sec * 1000000 + (RK_U64)time.tv_nsec / 1000; /* microseconds */
}

static void populate_venc_attr(VENC_CHN_ATTR_S *stAttr, RK_U32 fps, RK_U32 width,
                               RK_U32 height, RK_U32 vir_width, RK_U32 vir_height)
{
    memset(stAttr, 0, sizeof(*stAttr));
    venc_rate_control(&stAttr->stRcAttr, rk_encoder == 1, use_cbr, fps, gop_frames, (RK_U32)bitrate_kbps);

    stAttr->stVencAttr.enType = rk_encoder == 1 ? RK_VIDEO_ID_HEVC : RK_VIDEO_ID_AVC;
    stAttr->stVencAttr.u32Profile = rk_encoder == 1 ? H265E_PROFILE_MAIN : H264E_PROFILE_HIGH;
    stAttr->stVencAttr.enPixelFormat = RK_PIXEL_FORMAT;
    stAttr->stVencAttr.u32PicWidth = width;
    stAttr->stVencAttr.u32PicHeight = height;

    // Set virtual width/height to the capture buffer stride/height so VENC
    // reads the real DMA buffer layout instead of assuming packed dimensions.
    stAttr->stVencAttr.u32VirWidth = vir_width;
    stAttr->stVencAttr.u32VirHeight = vir_height;

    stAttr->stVencAttr.u32StreamBufCnt = 3;
    stAttr->stVencAttr.u32BufSize = get_frame_buffer_size(vir_width, vir_height);
    stAttr->stVencAttr.enMirror = MIRROR_NONE;
}

static pthread_t venc_read_thread;
static atomic_bool venc_running;
static atomic_bool idr_requested;
static uint32_t venc_generation;
static int32_t venc_codec;

// Keep capture metadata until Rockit returns the corresponding input PTS.
// Slots never retain DMA buffers. A miss only disables the queue measurement.
typedef struct {
    uint64_t submitted_us;
    uint64_t capture_us;
} capture_stamp_t;
enum { STAMP_COUNT = 32 };
static capture_stamp_t stamps[STAMP_COUNT];
static unsigned int stamp_index;
static pthread_mutex_t stamp_mutex = PTHREAD_MUTEX_INITIALIZER;

static void remember_capture(const struct v4l2_buffer *buf, uint64_t submitted)
{
    uint64_t capture = 0;
    if ((buf->flags & V4L2_BUF_FLAG_TIMESTAMP_MASK) == V4L2_BUF_FLAG_TIMESTAMP_MONOTONIC) {
        capture = (uint64_t)buf->timestamp.tv_sec * 1000000 + buf->timestamp.tv_usec;
        if (capture > submitted) capture = 0;
    }
    pthread_mutex_lock(&stamp_mutex);
    stamps[stamp_index++ % STAMP_COUNT] = (capture_stamp_t){submitted, capture};
    pthread_mutex_unlock(&stamp_mutex);
}

static uint64_t find_capture(uint64_t submitted)
{
    uint64_t capture = 0;
    pthread_mutex_lock(&stamp_mutex);
    for (size_t i = 0; i < STAMP_COUNT; ++i) {
        if (stamps[i].submitted_us == submitted) {
            capture = stamps[i].capture_us;
            break;
        }
    }
    pthread_mutex_unlock(&stamp_mutex);
    return capture;
}

// Execute on the capture thread, never race VENC channel teardown from the control socket.
void xkvm_video_request_idr(void)
{
    atomic_store(&idr_requested, true);
}

// Rockit also forwards channel frame-rate parameters to MPP. Read/modify the
// existing parameters so crop, wakeup and queue settings remain unchanged.
static void set_venc_channel_rate(RK_U32 fps)
{
    VENC_CHN_PARAM_S param = {0};
    RK_S32 ret = RK_MPI_VENC_GetChnParam(VENC_CHANNEL, &param);
    if (ret != RK_SUCCESS) {
        log_warn("VENC GetChnParam failed: %#x; using RC attributes", ret);
        return;
    }
    param.stFrameRate = venc_channel_rate(fps);
    ret = RK_MPI_VENC_SetChnParam(VENC_CHANNEL, &param);
    if (ret != RK_SUCCESS)
        log_warn("VENC SetChnParam failed: %#x; using RC attributes", ret);
}

// Only change the retry limit; keep Rockit's QP bounds and other RC defaults.
static void set_venc_reencode_limit(void)
{
    VENC_RC_PARAM_S rc = {0};
    RK_S32 ret = RK_MPI_VENC_GetRcParam(VENC_CHANNEL, &rc);
    if (ret != RK_SUCCESS) {
        log_warn("VENC GetRcParam failed: %#x; retaining SDK defaults", ret);
        return;
    }
    if (rk_encoder == 1)
        rc.stParamH265.s32MaxReEncodeTimes = reencode_limit;
    else
        rc.stParamH264.s32MaxReEncodeTimes = reencode_limit;
    ret = RK_MPI_VENC_SetRcParam(VENC_CHANNEL, &rc);
    if (ret != RK_SUCCESS)
        log_warn("VENC SetRcParam failed: %#x; retaining SDK defaults", ret);
}

// Cache a startup snapshot for getVideoLogStatus. Never issue SDK calls on
// the per-frame path or from a diagnostics request racing channel teardown.
static pthread_mutex_t status_mutex = PTHREAD_MUTEX_INITIALIZER;
static char encoder_status[512];

char *xkvm_video_encoder_status(void)
{
    pthread_mutex_lock(&status_mutex);
    char *copy = strdup(encoder_status);
    pthread_mutex_unlock(&status_mutex);
    return copy;
}

static void read_venc_status(RK_U32 requested_fps)
{
    VENC_CHN_ATTR_S attr = {0};
    VENC_CHN_PARAM_S param = {0};
    VENC_RC_PARAM_S qp = {0};
    RK_S32 a = RK_MPI_VENC_GetChnAttr(VENC_CHANNEL, &attr);
    RK_S32 p = RK_MPI_VENC_GetChnParam(VENC_CHANNEL, &param);
    RK_S32 q = RK_MPI_VENC_GetRcParam(VENC_CHANNEL, &qp);
    const VENC_FRAME_RATE_S *f = &param.stFrameRate;
    char rate[144] = "unavailable", channel[96] = "unavailable", quality[112] = "unavailable";
    if (a == RK_SUCCESS) {
        const VENC_RC_ATTR_S *rc = &attr.stRcAttr;
        bool hevc = attr.stVencAttr.enType == RK_VIDEO_ID_HEVC;
        if (rc->enRcMode == VENC_RC_MODE_H264VBR || rc->enRcMode == VENC_RC_MODE_H265VBR) {
            const VENC_H264_VBR_S *r = hevc ? &rc->stH265Vbr : &rc->stH264Vbr;
            snprintf(rate, sizeof(rate), "VBR %u/%u->%u/%u fps, target=%u max=%u kbps GOP=%u",
                     r->u32SrcFrameRateNum, r->u32SrcFrameRateDen, r->fr32DstFrameRateNum,
                     r->fr32DstFrameRateDen, r->u32BitRate, r->u32MaxBitRate, r->u32Gop);
        } else if (rc->enRcMode == VENC_RC_MODE_H264CBR || rc->enRcMode == VENC_RC_MODE_H265CBR) {
            const VENC_H264_CBR_S *r = hevc ? &rc->stH265Cbr : &rc->stH264Cbr;
            snprintf(rate, sizeof(rate), "CBR %u/%u->%u/%u fps, target=%u kbps GOP=%u",
                     r->u32SrcFrameRateNum, r->u32SrcFrameRateDen, r->fr32DstFrameRateNum,
                     r->fr32DstFrameRateDen, r->u32BitRate, r->u32Gop);
        }
    }
    if (p == RK_SUCCESS)
        snprintf(channel, sizeof(channel), "enabled=%d %d/%d->%d/%d fps", f->bEnable,
                 f->s32SrcFrmRateNum, f->s32SrcFrmRateDen, f->s32DstFrmRateNum, f->s32DstFrmRateDen);
    active_reencode_limit = -1;
    if (q == RK_SUCCESS) {
        if (rk_encoder == 1) {
            const VENC_PARAM_H265_S *r = &qp.stParamH265;
            active_reencode_limit = r->s32MaxReEncodeTimes;
            snprintf(quality, sizeof(quality), "QP=%u..%u IQP=%u..%u max_reencode=%d",
                     r->u32MinQp, r->u32MaxQp, r->u32MinIQp, r->u32MaxIQp, r->s32MaxReEncodeTimes);
        } else {
            const VENC_PARAM_H264_S *r = &qp.stParamH264;
            active_reencode_limit = r->s32MaxReEncodeTimes;
            snprintf(quality, sizeof(quality), "QP=%u..%u IQP=%u..%u max_reencode=%d",
                     r->u32MinQp, r->u32MaxQp, r->u32MinIQp, r->u32MaxIQp, r->s32MaxReEncodeTimes);
        }
    }
    if (active_reencode_limit != reencode_limit)
        log_warn("VENC max_reencode requested=%d readback=%d", reencode_limit, active_reencode_limit);
    pthread_mutex_lock(&status_mutex);
    snprintf(encoder_status, sizeof(encoder_status),
             "VENC H.26%d requested=%u fps; RC: %s; channel: %s; %s",
             rk_encoder == 1 ? 5 : 4, requested_fps, rate, channel, quality);
    log_info("%s", encoder_status);
    pthread_mutex_unlock(&status_mutex);
}

static void venc_start(RK_U32 fps, RK_U32 width, RK_U32 height, RK_U32 vir_width, RK_U32 vir_height)
{
    int32_t ret;
    VENC_CHN_ATTR_S stAttr;
    populate_venc_attr(&stAttr, fps, width, height, vir_width, vir_height);

    ret = RK_MPI_VENC_CreateChn(VENC_CHANNEL, &stAttr);
    if (ret != RK_SUCCESS) video_fatal("VENC CreateChn", ret);

    set_venc_channel_rate(fps);
    set_venc_reencode_limit();
    set_vui_bt709_limited();

    VENC_RECV_PIC_PARAM_S stRecvParam;
    memset(&stRecvParam, 0, sizeof(VENC_RECV_PIC_PARAM_S));
    stRecvParam.s32RecvPicNum = -1;
    ret = RK_MPI_VENC_StartRecvFrame(VENC_CHANNEL, &stRecvParam);
    if (ret != RK_SUCCESS) video_fatal("VENC StartRecvFrame", ret);

    read_venc_status(fps);
    ++venc_generation;
    venc_codec = rk_encoder;
    venc_running = true;
    int rc = pthread_create(&venc_read_thread, NULL, venc_read_stream, NULL);
    if (rc != 0) video_fatal("create VENC reader", rc);
}

// Only the capture thread owns VENC. A successful start always has a
// joinable reader; do not destroy its channel until the reader has left.
static void venc_stop(void)
{
    venc_running = false;
    int rc = RK_MPI_VENC_StopRecvFrame(VENC_CHANNEL);
    if (rc != RK_SUCCESS) video_fatal("VENC StopRecvFrame", rc);
    rc = pthread_join(venc_read_thread, NULL);
    if (rc != 0) video_fatal("join VENC reader", rc);
    rc = RK_MPI_VENC_DestroyChn(VENC_CHANNEL);
    if (rc != RK_SUCCESS) video_fatal("VENC DestroyChn", rc);

    pthread_mutex_lock(&status_mutex);
    encoder_status[0] = '\0';
    pthread_mutex_unlock(&status_mutex);
}

struct buffer
{
    struct v4l2_plane plane_buffer;
    MB_BLK mb_blk;
};

enum { input_buffer_count = 3 };

static pthread_t format_thread;
static void *run_detect_format(void *arg);

int video_init(int32_t kbps)
{
    bitrate_kbps = (kbps >= 1000 && kbps <= 20000) ? kbps : 5000;
    int rc = RK_MPI_SYS_Init();
    if (rc != RK_SUCCESS) return rc;
    sub_dev_fd = open(SUB_DEV, O_RDWR | O_NONBLOCK | O_CLOEXEC);
    if (sub_dev_fd < 0) return errno;

    MB_POOL_CONFIG_S pool = {
        .u64MBSize = CAPTURE_BUFFER_CAPACITY,
        .u32MBCnt = input_buffer_count,
        .enAllocType = MB_ALLOC_TYPE_DMA,
        .bPreAlloc = RK_TRUE,
    };
    memPool = RK_MPI_MB_CreatePool(&pool);
    if (memPool == MB_INVALID_POOLID) return ENOMEM;
    return pthread_create(&format_thread, NULL, run_detect_format, NULL);
}

static void *venc_read_stream(void *arg)
{
    (void)arg;
    VENC_PACK_S pack = {0};
    VENC_STREAM_S stFrame = {.pstPack = &pack};
    while (venc_running)
    {
        int rc = RK_MPI_VENC_GetStream(VENC_CHANNEL, &stFrame, 200);
        if (rc == RK_ERR_VENC_BUF_EMPTY) continue;
        if (rc != RK_SUCCESS) {
            // StopRecvFrame can wake a blocked reader during normal teardown.
            if (!venc_running) break;
            video_fatal("VENC GetStream", rc);
        }
        xkvm_frame_timing_t timing = {
            .encoded_us = get_us(),
            .capture_us = find_capture(pack.u64PTS),
            .submitted_us = pack.u64PTS,
            .generation = venc_generation,
            .codec = venc_codec,
            .max_reencode = active_reencode_limit,
        };
        void *data = RK_MPI_MB_Handle2VirAddr(pack.pMbBlk);
        if (!data) video_fatal("map VENC output", EFAULT);
        video_send_frame(data, (ssize_t)pack.u32Len, &timing);
        rc = RK_MPI_VENC_ReleaseStream(VENC_CHANNEL, &stFrame);
        if (rc != RK_SUCCESS) video_fatal("VENC ReleaseStream", rc);
    }
    return NULL;
}

// lifecycle_mutex serializes format changes and control commands. The
// capture thread reads an immutable mode until its owner joins it.
static uint32_t detected_width, detected_height, detected_fps;
static atomic_bool detected_signal;
static pthread_mutex_t lifecycle_mutex = PTHREAD_MUTEX_INITIALIZER;
static pthread_t streaming_thread;
enum { STREAM_IDLE, STREAM_ACTIVE, STREAM_STOPPING };
static atomic_uchar stream_status;

uint8_t video_get_streaming_status(void)
{
    return stream_status;
}

static void report_capture_out_of_range(uint32_t width, uint32_t height)
{
    detected_signal = false;
    video_report_format(false, "out_of_range", width, height, 0);
}

// A missing signal, an unsupported mode and an explicit stop are not
// failures. Only retry temporary capture stalls while a signal is present.
static bool capturing(void)
{
    return stream_status == STREAM_ACTIVE && detected_signal;
}

static int queue_buffers(int fd, struct buffer buffers[])
{
    struct v4l2_requestbuffers req = {
        .count = input_buffer_count,
        .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE,
        .memory = V4L2_MEMORY_DMABUF,
    };
    if (video_ioctl(fd, VIDIOC_REQBUFS, &req) < 0) return errno;
    if (req.count < input_buffer_count) return ENOBUFS;

    for (unsigned i = 0; i < input_buffer_count; i++) {
        struct v4l2_plane *plane = &buffers[i].plane_buffer;
        struct v4l2_buffer buf = {
            .type = req.type, .memory = req.memory, .index = i,
            .m.planes = plane, .length = 1,
        };
        if (video_ioctl(fd, VIDIOC_QUERYBUF, &buf) < 0) return errno;
        if (plane->length > CAPTURE_BUFFER_CAPACITY) return ERANGE;
        MB_BLK blk = RK_MPI_MB_GetMB(memPool, plane->length, RK_FALSE);
        if (!blk) video_fatal("allocate capture buffer", ENOMEM);
        buffers[i].mb_blk = blk;
        plane->m.fd = RK_MPI_MB_Handle2Fd(blk);
        if (plane->m.fd < 0) video_fatal("map capture buffer", EBADF);
        if (video_ioctl(fd, VIDIOC_QBUF, &buf) < 0) {
            // This driver returns EFAULT for unsupported capture sizes.
            return errno == EFAULT ? ERANGE : errno;
        }
    }
    return 0;
}

static void release_buffers(int fd, struct buffer buffers[])
{
    struct v4l2_requestbuffers req = {
        .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE,
        .memory = V4L2_MEMORY_DMABUF,
    };
    if (video_ioctl(fd, VIDIOC_REQBUFS, &req) < 0)
        video_fatal("free V4L2 buffers", errno);
    for (unsigned i = 0; i < input_buffer_count; i++) {
        if (!buffers[i].mb_blk) continue;
        int rc = RK_MPI_MB_ReleaseMB(buffers[i].mb_blk);
        if (rc != RK_SUCCESS) video_fatal("release capture buffer", rc);
    }
}

static void capture_frames(int fd, const struct v4l2_pix_format_mplane *pix, unsigned *stalls)
{
    // V4L2's packed UYVY stride, not the encoder's internal alignment.
    uint32_t stride = pix->plane_fmt[0].bytesperline;
    uint32_t size = pix->plane_fmt[0].sizeimage;
    uint32_t vir_width = stride ? stride / 2 : RK_ALIGN_2(pix->width);
    uint32_t vir_height = stride && size % stride == 0 && size / stride >= pix->height
                              ? size / stride : RK_ALIGN_2(pix->height);
    venc_start(detected_fps, pix->width, pix->height, vir_width, vir_height);

    struct pollfd input = {.fd = fd, .events = POLLIN};
    uint32_t num = 0;
    while (capturing()) {
        int rc = poll(&input, 1, 1000);
        if (rc < 0 && errno == EINTR) continue;
        if (rc < 0) video_fatal("poll capture", errno);
        if (!capturing()) break;
        if (rc == 0 || !(input.revents & POLLIN)) {
            (*stalls)++;
            break;
        }

        struct v4l2_plane plane = {0};
        struct v4l2_buffer buf = {
            .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE, .memory = V4L2_MEMORY_DMABUF,
            .m.planes = &plane, .length = 1,
        };
        if (video_ioctl(fd, VIDIOC_DQBUF, &buf) < 0) {
            if (errno == EAGAIN) continue;
            if (errno == EIO || !capturing()) {
                (*stalls)++;
                break;
            }
            video_fatal("VIDIOC_DQBUF", errno);
        }
        *stalls = 0;
        MB_BLK blk = RK_MPI_MMZ_Fd2Handle(plane.m.fd);
        if (!blk) video_fatal("lookup capture buffer", EBADF);
        VIDEO_FRAME_INFO_S frame = {0};
        frame.stVFrame.pMbBlk = blk;
        frame.stVFrame.u32Width = pix->width;
        frame.stVFrame.u32Height = pix->height;
        frame.stVFrame.u32VirWidth = vir_width;
        frame.stVFrame.u32VirHeight = vir_height;
        frame.stVFrame.u32TimeRef = num++;
        if (atomic_exchange(&idr_requested, false)) {
            // RK3566 Rockit rejects bInstant=RK_TRUE.
            rc = RK_MPI_VENC_RequestIDR(VENC_CHANNEL, RK_FALSE);
            if (rc != RK_SUCCESS) log_warn("RequestIDR failed: %x", rc);
        }
        frame.stVFrame.u64PTS = get_us();
        remember_capture(&buf, frame.stVFrame.u64PTS);
        frame.stVFrame.enPixelFormat = RK_PIXEL_FORMAT;
        frame.stVFrame.enCompressMode = COMPRESS_MODE_NONE;
        rc = RK_MPI_VENC_SendFrame(VENC_CHANNEL, &frame, 2000);
        if (rc != RK_SUCCESS && capturing()) {
            usleep(1000);
            rc = RK_MPI_VENC_SendFrame(VENC_CHANNEL, &frame, 2000);
            if (rc != RK_SUCCESS && capturing()) video_fatal("VENC SendFrame", rc);
        }
        if (video_ioctl(fd, VIDIOC_QBUF, &buf) < 0 && capturing())
            video_fatal("VIDIOC_QBUF", errno);
    }
}

static void *run_video_stream(void *arg)
{
    (void)arg;
    unsigned stalls = 0;
    while (stream_status == STREAM_ACTIVE) {
        if (!detected_signal) {
            stalls = 0;
            usleep(10000);
            continue;
        }
        int fd = open(VIDEO_DEV, O_RDWR | O_NONBLOCK | O_CLOEXEC);
        if (fd < 0) video_fatal("open " VIDEO_DEV, errno);

        enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
        struct v4l2_format fmt = {.type = type};
        struct v4l2_pix_format_mplane *pix = &fmt.fmt.pix_mp;
        pix->width = detected_width;
        pix->height = detected_height;
        pix->pixelformat = V4L2_PIXEL_FORMAT;
        pix->field = V4L2_FIELD_ANY;
        pix->colorspace = V4L2_COLORSPACE_REC709;
        pix->ycbcr_enc = V4L2_YCBCR_ENC_709;
        pix->quantization = V4L2_QUANTIZATION_LIM_RANGE;
        pix->xfer_func = V4L2_XFER_FUNC_709;

        if (video_ioctl(fd, VIDIOC_S_FMT, &fmt) < 0) {
            int err = errno;
            close(fd);
            if (capturing() && ++stalls >= 3) video_fatal("VIDIOC_S_FMT", err);
            usleep(100000);
            continue;
        }
        if (pix->plane_fmt[0].sizeimage > CAPTURE_BUFFER_CAPACITY) {
            report_capture_out_of_range(pix->width, pix->height);
            close(fd);
            continue;
        }

        struct buffer buffers[input_buffer_count] = {0};
        int err = queue_buffers(fd, buffers);
        if (err == ERANGE) {
            report_capture_out_of_range(pix->width, pix->height);
        } else if (err != 0) {
            if (capturing()) video_fatal("prepare V4L2 buffers", err);
        } else if (video_ioctl(fd, VIDIOC_STREAMON, &type) < 0) {
            if (capturing()) video_fatal("VIDIOC_STREAMON", errno);
        } else {
            capture_frames(fd, pix, &stalls);
            if (video_ioctl(fd, VIDIOC_STREAMOFF, &type) < 0)
                video_fatal("VIDIOC_STREAMOFF", errno);
            venc_stop();
        }
        release_buffers(fd, buffers);
        close(fd);
        if (stalls >= 3 && capturing()) video_fatal("capture", ETIMEDOUT);
    }
    return NULL;
}

static void start_streaming_locked(void)
{
    if (stream_status != STREAM_IDLE) return;
    stream_status = STREAM_ACTIVE;
    int rc = pthread_create(&streaming_thread, NULL, run_video_stream, NULL);
    if (rc != 0) video_fatal("create capture thread", rc);
    video_send_format_report();
}

static void stop_streaming_locked(void)
{
    if (stream_status == STREAM_IDLE) return;
    stream_status = STREAM_STOPPING;
    video_send_format_report();
    int rc = pthread_join(streaming_thread, NULL);
    if (rc != 0) video_fatal("join capture thread", rc);
    stream_status = STREAM_IDLE;
    video_send_format_report();
}

int video_start_streaming(void)
{
    pthread_mutex_lock(&lifecycle_mutex);
    start_streaming_locked();
    pthread_mutex_unlock(&lifecycle_mutex);
    return 0;
}

void video_stop_streaming(void)
{
    pthread_mutex_lock(&lifecycle_mutex);
    stop_streaming_locked();
    pthread_mutex_unlock(&lifecycle_mutex);
}

void video_shutdown(void)
{
    if (atomic_exchange(&should_exit, true)) return;
    int rc = pthread_join(format_thread, NULL);
    if (rc != 0) video_fatal("join HDMI detector", rc);
    video_stop_streaming();
    close(sub_dev_fd);
    rc = RK_MPI_MB_DestroyPool(memPool);
    if (rc != RK_SUCCESS) video_fatal("destroy capture pool", rc);
}

static void update_format(const struct v4l2_bt_timings *bt)
{
    double rate = hdmi_frame_rate(bt);
    uint32_t fps = venc_nominal_fps(rate);
    pthread_mutex_lock(&lifecycle_mutex);
    bool changed = !detected_signal || bt->width != detected_width ||
                   bt->height != detected_height || fps != detected_fps;
    bool restart = changed && stream_status == STREAM_ACTIVE;
    if (restart) stop_streaming_locked();
    if (changed) {
        detected_width = bt->width;
        detected_height = bt->height;
        detected_fps = fps;
        detected_signal = true;
    }
    video_report_format(true, NULL, bt->width, bt->height, rate);
    if (restart) start_streaming_locked();
    pthread_mutex_unlock(&lifecycle_mutex);
}

static void *run_detect_format(void *arg)
{
    (void)arg;
    struct v4l2_event_subscription sub = {.type = V4L2_EVENT_SOURCE_CHANGE};
    if (video_ioctl(sub_dev_fd, VIDIOC_SUBSCRIBE_EVENT, &sub) < 0)
        video_fatal("VIDIOC_SUBSCRIBE_EVENT", errno);

    struct pollfd events = {.fd = sub_dev_fd, .events = POLLPRI};
    while (!should_exit) {
        struct v4l2_dv_timings timings = {0};
        if (video_ioctl(sub_dev_fd, VIDIOC_QUERY_DV_TIMINGS, &timings) == 0) {
            update_format(&timings.bt);
        } else {
            const char *error;
            switch (errno) {
            case ENOLINK: error = "no_signal"; break;
            case ENOLCK: error = "no_lock"; break;
            case ERANGE: error = "out_of_range"; break;
            case EAGAIN: usleep(10000); continue;
            default: video_fatal("VIDIOC_QUERY_DV_TIMINGS", errno);
            }
            detected_signal = false;
            video_report_format(false, error, 0, 0, 0);
        }

        // Wait for a source change, with a bounded wait for standalone shutdown.
        while (!should_exit) {
            int rc = poll(&events, 1, 500);
            if (rc == 0 || (rc < 0 && errno == EINTR)) continue;
            if (rc < 0) video_fatal("poll HDMI", errno);
            if (!(events.revents & POLLPRI)) video_fatal("HDMI event source", EIO);
            struct v4l2_event ev;
            if (video_ioctl(sub_dev_fd, VIDIOC_DQEVENT, &ev) < 0) {
                if (errno == EAGAIN) continue;
                video_fatal("VIDIOC_DQEVENT", errno);
            }
            if (ev.type == V4L2_EVENT_SOURCE_CHANGE) break;
        }
    }
    return NULL;
}

int video_set_rate_control(int32_t kbps, bool cbr, int32_t gop, int32_t max_reencode)
{
    if (max_reencode < 0 || max_reencode > 3 || !(kbps >= 1000 && kbps <= 20000) ||
        (gop != 30 && gop != 60 && gop != 120 && gop != 300)) {
        return -1;
    }
    pthread_mutex_lock(&lifecycle_mutex);
    if (bitrate_kbps != kbps || use_cbr != cbr || gop_frames != (RK_U32)gop ||
        reencode_limit != max_reencode) {
        bool restart = stream_status == STREAM_ACTIVE;
        if (restart) stop_streaming_locked();
        bitrate_kbps = kbps;
        use_cbr = cbr;
        gop_frames = (RK_U32)gop;
        reencode_limit = max_reencode;
        if (restart) start_streaming_locked();
    }
    pthread_mutex_unlock(&lifecycle_mutex);
    return 0;
}

int32_t video_get_bitrate_kbps(void) {
    return bitrate_kbps;
}

int video_set_encoder(int32_t encoder) {
    if (encoder != 0 && encoder != 1) return -1;
    pthread_mutex_lock(&lifecycle_mutex);
    if (rk_encoder != encoder) {
        bool restart = stream_status == STREAM_ACTIVE;
        if (restart) stop_streaming_locked();
        rk_encoder = encoder;
        if (restart) start_streaming_locked();
    }
    pthread_mutex_unlock(&lifecycle_mutex);
    return 0;
}

int32_t video_get_encoder(void) {
    return rk_encoder;
}
