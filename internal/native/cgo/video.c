/*
 * Supported Pixel Formats (Camera video-camera0 → Rockchip Encoder)
 * ===================================================================
 * 
 * Format    | V4L2 Constant          | Rockchip Constant        | bpp | Notes
 * ----------|------------------------|--------------------------|-----|---------------------------
 * YUV 4:2:2 Formats (16 bpp)
 * ----------|------------------------|--------------------------|-----|---------------------------
 * UYVY  [0] | V4L2_PIX_FMT_UYVY      | RK_FMT_YUV422_UYVY       | 16  | Default
 * 422P  [1] | V4L2_PIX_FMT_YUV422P   | RK_FMT_YUV422P           | 16  | Planar Y/U/V
 * NV16  [2] | V4L2_PIX_FMT_NV16      | RK_FMT_YUV422SP          | 16  | Semi-planar Y/UV
 * NV61  [3] | V4L2_PIX_FMT_NV61      | RK_FMT_YUV422SP_VU       | 16  | Semi-planar Y/VU
 * YM16  [4] | V4L2_PIX_FMT_NV16M     | RK_FMT_YUV422SP          | 16  | Multi-planar Y/UV
 * ----------|------------------------|--------------------------|-----|---------------------------
 * YUV 4:2:0 Formats (12 bpp - Best for encoding)
 * ----------|------------------------|--------------------------|-----|---------------------------
 * NV21  [5] | V4L2_PIX_FMT_NV21      | RK_FMT_YUV420SP_VU       | 12  | Best for encoding
 * NV12  [6] | V4L2_PIX_FMT_NV12      | RK_FMT_YUV420SP          | 12  | Best for encoding
 * NM21  [7] | V4L2_PIX_FMT_NV21M     | RK_FMT_YUV420SP_VU       | 12  | Multi-planar Y/VU
 * NM12  [8] | V4L2_PIX_FMT_NV12M     | RK_FMT_YUV420SP          | 12  | Multi-planar Y/UV
 * YU12  [9] | V4L2_PIX_FMT_YUV420    | RK_FMT_YUV420P           | 12  | Planar Y/U/V (I420)
 * ----------|------------------------|--------------------------|-----|---------------------------
 * YUV 4:4:4 Formats (24 bpp - Highest quality)
 * ----------|------------------------|--------------------------|-----|---------------------------
 * YM24 [10] | V4L2_PIX_FMT_YUV444M   | RK_FMT_YUV444P           | 24  | Planar 4:4:4, max quality
 * ----------|------------------------|--------------------------|-----|---------------------------
 * 
 * Recommendations:
 *   - NV12/NV21: Best for H.264/H.265 encoding (industry standard, 25% less bandwidth than 4:2:2)
 *   - UYVY:      Default choice (good quality, simple packed format)
 *   - NV16/NV61: Alternative 4:2:2 (better memory layout than UYVY)
 *   - YM24:      Maximum quality (2x bandwidth of 4:2:2, no chroma subsampling)
 */

#define _GNU_SOURCE
#include <unistd.h>
#include <time.h>
#include <rk_type.h>
#include <rk_mpi_venc.h>
#include <rk_mpi_sys.h>
#include <string.h>
#include <rk_debug.h>
#include <malloc.h>
#include <stdbool.h>
#include <rk_mpi_mb.h>
#include <fcntl.h>
#include <linux/videodev2.h>
#include <sys/ioctl.h>
#include <errno.h>
#include <unistd.h>
#include <stdatomic.h>
#include <sys/socket.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <rk_mpi_mmz.h>
#include <pthread.h>
#include <assert.h>
#include <sys/un.h>
#include <sys/socket.h>
#include "video.h"
#include "venc_rate.h"
#include "ctrl.h"
#include "log.h"

#define VIDEO_DEV "/dev/video-camera0"
#define SUB_DEV "/dev/v4l-subdev3"
#define SLEEP_MODE_FILE "/sys/devices/platform/ff470000.i2c/i2c-4/4-000f/sleep_mode"

#define RK_ALIGN(x, a) (((x) + (a)-1) & ~((a)-1))
#define RK_ALIGN_2(x) RK_ALIGN(x, 2)
#define RK_ALIGN_16(x) RK_ALIGN(x, 16)
#define RK_ALIGN_32(x) RK_ALIGN(x, 32)

// Use packed 4:2:2 to avoid the chroma downsampling/siting artifacts seen
// with NV12 4:2:0 on sharp desktop/video capture content.
#define RK_PIXEL_FORMAT RK_FMT_YUV422_UYVY
#define V4L2_PIXEL_FORMAT V4L2_PIX_FMT_UYVY
#define CAPTURE_BUFFER_CAPACITY ((RK_U64)1920 * 1080 * 3)

int sub_dev_fd = -1;
#define VENC_CHANNEL 0
MB_POOL memPool = MB_INVALID_POOLID;

bool sleep_mode_available = false;
static atomic_bool should_exit;
float bitrate_kbps = 5000.0f; // Store bitrate in kbps (1000-20000)
int32_t rk_encoder = 0; // 0=H.264, 1=H.265
static bool use_cbr = false;
static RK_U32 gop_frames = 30;
static int32_t reencode_limit;
static int32_t active_reencode_limit = -1;

static void *venc_read_stream(void *arg);

static RK_U32 get_frame_buffer_size(RK_U32 vir_width, RK_U32 vir_height)
{
    switch (RK_PIXEL_FORMAT)
    {
    case RK_FMT_YUV422_UYVY:
        return vir_width * vir_height * 2;
    case RK_FMT_YUV420SP:
    default:
        return vir_width * vir_height * 3 / 2;
    }
}

static RK_U32 get_vir_width_from_bytesperline(RK_U32 width, RK_U32 bytesperline)
{
    if (bytesperline == 0)
    {
        return RK_ALIGN_2(width);
    }

    switch (V4L2_PIXEL_FORMAT)
    {
    case V4L2_PIX_FMT_UYVY:
        return bytesperline / 2;
    case V4L2_PIX_FMT_NV12:
    default:
        return bytesperline;
    }
}

static RK_U32 get_vir_height_from_sizeimage(RK_U32 height, RK_U32 bytesperline, RK_U32 sizeimage)
{
    RK_U32 fallback = RK_ALIGN_2(height);
    if (bytesperline == 0 || sizeimage == 0)
    {
        return fallback;
    }

    RK_U32 derived_height = fallback;
    switch (V4L2_PIXEL_FORMAT)
    {
    case V4L2_PIX_FMT_UYVY:
        if (sizeimage % bytesperline == 0)
        {
            derived_height = sizeimage / bytesperline;
        }
        break;
    case V4L2_PIX_FMT_NV12:
    default:
    {
        uint64_t numerator = (uint64_t)sizeimage * 2;
        uint64_t denominator = (uint64_t)bytesperline * 3;
        if (denominator > 0 && numerator % denominator == 0)
        {
            derived_height = (RK_U32)(numerator / denominator);
        }
        break;
    }
    }

    return derived_height >= height ? derived_height : fallback;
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

RK_U64 get_us()
{
    struct timespec time = {0, 0};
    clock_gettime(CLOCK_MONOTONIC, &time);
    return (RK_U64)time.tv_sec * 1000000 + (RK_U64)time.tv_nsec / 1000; /* microseconds */
}

static void ensure_sleep_mode_disabled()
{
    if (!sleep_mode_available)
    {
        return;
    }

    int fd = open(SLEEP_MODE_FILE, O_RDWR);
    if (fd < 0)
    {
        log_error("Failed to open sleep mode file: %s", strerror(errno));
        return;
    }
    lseek(fd, 0, SEEK_SET);
    char buffer[1];
    read(fd, buffer, 1);
    if (buffer[0] == '0') {
        close(fd);
        return;
    }
    log_warn("HDMI sleep mode is not disabled, disabling it");
    lseek(fd, 0, SEEK_SET);
    write(fd, "0", 1);
    close(fd);

    usleep(1000); // give some time to the system to disable the sleep mode
    return;
}

static void detect_sleep_mode()
{
    if (access(SLEEP_MODE_FILE, F_OK) != 0) {
        sleep_mode_available = false;
        return;
    }
    sleep_mode_available = true;
    ensure_sleep_mode_disabled();
}

double calculate_bitrate(float bitrate_factor, int width, int height)
{
    const int32_t base_bitrate_high = 2000;
    const int32_t base_bitrate_low = 512;

    double pixels = (double)width * height;
    double ref_pixels = 1920.0 * 1080.0;

    double scale_factor = pixels / ref_pixels;

    int32_t base_bitrate = base_bitrate_low + (int32_t)((base_bitrate_high - base_bitrate_low) * bitrate_factor);

    int32_t bitrate = (int32_t)(base_bitrate * scale_factor);

    const int32_t min_bitrate = 100;
    if (bitrate < min_bitrate)
    {
        bitrate = min_bitrate;
    }

    return bitrate;
}

static void populate_venc_attr(VENC_CHN_ATTR_S *stAttr, RK_U32 fps, RK_U32 width,
                               RK_U32 height, RK_U32 vir_width, RK_U32 vir_height)
{
    memset(stAttr, 0, sizeof(*stAttr));
    venc_rate_control(&stAttr->stRcAttr, rk_encoder == 1, use_cbr, fps, gop_frames, (RK_U32)bitrate_kbps);

    // Set video type based on encoder
    if (rk_encoder == 1) {
        stAttr->stVencAttr.enType = RK_VIDEO_ID_HEVC;
    } else {
        stAttr->stVencAttr.enType = RK_VIDEO_ID_AVC;
    }
    
    stAttr->stVencAttr.enPixelFormat = RK_PIXEL_FORMAT;
    
    // Set profile based on encoder type
    if (rk_encoder == 1) {
        stAttr->stVencAttr.u32Profile = H265E_PROFILE_MAIN;
    } else {
        stAttr->stVencAttr.u32Profile = H264E_PROFILE_HIGH;
    }
    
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

pthread_t *venc_read_thread = NULL;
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

// Execute on the capture thread, never race VENC channel teardown from gRPC.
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

static int32_t venc_start(RK_U32 fps, RK_U32 width, RK_U32 height, RK_U32 vir_width, RK_U32 vir_height)
{
    int32_t ret;
    VENC_CHN_ATTR_S stAttr;
    populate_venc_attr(&stAttr, fps, width, height, vir_width, vir_height);

    ret = RK_MPI_VENC_CreateChn(VENC_CHANNEL, &stAttr);
    if (ret < 0)
    {
        RK_LOGE("error RK_MPI_VENC_CreateChn, %d", ret);
        return ret;
    }

    set_venc_channel_rate(fps);
    set_venc_reencode_limit();
    set_vui_bt709_limited();

    VENC_RECV_PIC_PARAM_S stRecvParam;
    memset(&stRecvParam, 0, sizeof(VENC_RECV_PIC_PARAM_S));
    stRecvParam.s32RecvPicNum = -1;
    ret = RK_MPI_VENC_StartRecvFrame(VENC_CHANNEL, &stRecvParam);
    if (ret < 0)
    {
        RK_LOGE("error RK_MPI_VENC_StartRecvFrame, %d", ret);
        return ret;
    }

    read_venc_status(fps);
    ++venc_generation;
    venc_codec = rk_encoder;
    venc_running = true;
    venc_read_thread = malloc(sizeof(pthread_t));
    if (pthread_create(venc_read_thread, NULL, venc_read_stream, NULL) != 0)
    {
        RK_LOGE("Failed to create venc_read_thread");
        return RK_FAILURE;
    }

    return RK_SUCCESS;
}

static int32_t venc_stop()
{
    venc_running = false;
    pthread_mutex_lock(&status_mutex);
    encoder_status[0] = '\0';
    pthread_mutex_unlock(&status_mutex);

    int32_t ret;
    ret = RK_MPI_VENC_StopRecvFrame(VENC_CHANNEL);
    if (ret != RK_SUCCESS)
    {
        RK_LOGE("Failed to stop receiving frames for VENC_CHANNEL, error code: %d", ret);
        return ret;
    }

    if (venc_read_thread != NULL)
    {
        pthread_join(*venc_read_thread, NULL);
        free(venc_read_thread);
        venc_read_thread = NULL;
    }

    ret = RK_MPI_VENC_DestroyChn(VENC_CHANNEL);
    if (ret != RK_SUCCESS)
    {
        RK_LOGE("Failed to destroy VENC_CHANNEL, error code: %d", ret);
        return ret;
    }

    return RK_SUCCESS;
}

struct buffer
{
    struct v4l2_plane plane_buffer;
    MB_BLK mb_blk;
};

const int input_buffer_count = 3;

static int32_t buf_init()
{
    MB_POOL_CONFIG_S stMbPoolCfg;
    memset(&stMbPoolCfg, 0, sizeof(MB_POOL_CONFIG_S));
    stMbPoolCfg.u64MBSize = CAPTURE_BUFFER_CAPACITY;
    stMbPoolCfg.u32MBCnt = input_buffer_count;
    stMbPoolCfg.enAllocType = MB_ALLOC_TYPE_DMA;
    stMbPoolCfg.bPreAlloc = RK_TRUE;
    memPool = RK_MPI_MB_CreatePool(&stMbPoolCfg);
    if (memPool == MB_INVALID_POOLID)
    {
        return -1;
    }
    log_info("created memory pool");

    return RK_SUCCESS;
}

pthread_t *format_thread = NULL;

int video_init(float factor)
{
    detect_sleep_mode();

    // Validate and set bitrate (factor is now bitrate in kbps)
    if (factor < 1000 || factor > 20000) {
        bitrate_kbps = 5000.0f; // Default to 5000 kbps
    } else {
        bitrate_kbps = factor;
    }

    if (RK_MPI_SYS_Init() != RK_SUCCESS)
    {
        log_error("RK_MPI_SYS_Init failed");
        return RK_FAILURE;
    }

    if (sub_dev_fd < 0)
    {
        sub_dev_fd = open(SUB_DEV, O_RDWR);
        if (sub_dev_fd < 0)
        {
            log_error("failed to open control sub device %s: %s", SUB_DEV, strerror(errno));
            return errno;
        }
        log_info("opened control sub device %s", SUB_DEV);
    }

    int32_t ret = buf_init();
    if (ret != RK_SUCCESS)
    {
        log_error("buf_init failed with error: %d", ret);
        return ret;
    }
    log_info("buf_init completed successfully");

    format_thread = malloc(sizeof(pthread_t));
    pthread_create(format_thread, NULL, run_detect_format, NULL);
    return RK_SUCCESS;
}

/**
 * @brief Continuously reads encoded video streams and sends them over unix socket.
 *
 * @param arg Unused parameter (void pointer for thread compatibility)
 * @return NULL Always returns NULL
 */
static void *venc_read_stream(void *arg)
{
    (void)arg;
    void *pData = RK_NULL;
    int loopCount = 0;
    int s32Ret;

    VENC_STREAM_S stFrame;
    stFrame.pstPack = malloc(sizeof(VENC_PACK_S));
    while (venc_running)
    {
        log_trace("RK_MPI_VENC_GetStream");
        s32Ret = RK_MPI_VENC_GetStream(VENC_CHANNEL, &stFrame, 200); // blocks max 200ms
        if (s32Ret == RK_SUCCESS)
        {
            RK_U64 nowUs = get_us();
            log_trace("chn:0, loopCount:%d enc->seq:%d wd:%d pts=%lu delay=%luus",
                   loopCount, stFrame.u32Seq, stFrame.pstPack->u32Len,
                   stFrame.pstPack->u64PTS, nowUs - stFrame.pstPack->u64PTS);
            pData = RK_MPI_MB_Handle2VirAddr(stFrame.pstPack->pMbBlk);
            xkvm_frame_timing_t timing = {
                .capture_us = find_capture(stFrame.pstPack->u64PTS),
                .submitted_us = stFrame.pstPack->u64PTS,
                .encoded_us = nowUs,
                .generation = venc_generation,
                .codec = venc_codec,
                .max_reencode = active_reencode_limit,
            };
            video_send_frame(pData, (ssize_t)stFrame.pstPack->u32Len, &timing);
            s32Ret = RK_MPI_VENC_ReleaseStream(VENC_CHANNEL, &stFrame);
            if (s32Ret != RK_SUCCESS)
            {
                log_error("RK_MPI_VENC_ReleaseStream fail %x", s32Ret);
            }
            loopCount++;
        }
        else
        {
            if (s32Ret == RK_ERR_VENC_BUF_EMPTY)
            {
                continue;
            }
            log_error("RK_MPI_VENC_GetStream fail %x", s32Ret);
            break;
        }
    }
    log_info("exiting venc_read_stream");
    free(stFrame.pstPack);
    return NULL;
}

static atomic_uint detected_width, detected_height, detected_fps;
static atomic_bool detected_signal;
static atomic_bool streaming_flag;
static atomic_bool streaming_stopped = true;
static pthread_mutex_t lifecycle_mutex = PTHREAD_MUTEX_INITIALIZER;
static pthread_t *streaming_thread;

static void set_streaming_flag(bool flag)
{
    streaming_flag = flag;
    video_send_format_report();
}

static void set_streaming_stopped(bool stopped)
{
    streaming_stopped = stopped;
    video_send_format_report();
}

static void report_capture_out_of_range(uint32_t width, uint32_t height)
{
    detected_signal = false;
    video_report_format(false, "out_of_range", width, height, 0);
}

static void cleanup_capture_setup(int video_dev_fd, struct buffer buffers[])
{
    struct v4l2_requestbuffers req_free;
    memset(&req_free, 0, sizeof(req_free));
    req_free.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
    req_free.memory = V4L2_MEMORY_DMABUF;

    if (ioctl(video_dev_fd, VIDIOC_REQBUFS, &req_free) < 0)
    {
        log_error("Failed to free V4L2 buffers: %s", strerror(errno));
    }

    for (int i = 0; i < input_buffer_count; i++)
    {
        if (buffers[i].mb_blk != NULL)
        {
            RK_MPI_MB_ReleaseMB(buffers[i].mb_blk);
        }
    }

    close(video_dev_fd);
}

void write_buffer_to_file(const uint8_t *buffer, size_t length, const char *filename)
{
    FILE *file = fopen(filename, "wb");
    fwrite(buffer, 1, length, file);
    fclose(file);
}

void *run_video_stream(void *arg)
{
    enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;

    log_info("running video stream");

    set_streaming_stopped(false);
    while (streaming_flag)
    {
        if (detected_signal == false)
        {
            usleep(10000); // Reduced to 10ms for better responsiveness to streaming_flag changes
            continue;
        }

        int video_dev_fd = open(VIDEO_DEV, O_RDWR);
        if (video_dev_fd < 0)
        {
            log_error("failed to open video capture device %s: %s", VIDEO_DEV, strerror(errno));
            usleep(1000000);
            continue;
        }
        log_info("opened video capture device %s", VIDEO_DEV);

        uint32_t width = detected_width;
        uint32_t height = detected_height;
        uint32_t fps = detected_fps;
        struct v4l2_format fmt;
        memset(&fmt, 0, sizeof(struct v4l2_format));
        fmt.type = type;
        fmt.fmt.pix_mp.width = width;
        fmt.fmt.pix_mp.height = height;
        fmt.fmt.pix_mp.pixelformat = V4L2_PIXEL_FORMAT;
        fmt.fmt.pix_mp.field = V4L2_FIELD_ANY;
        fmt.fmt.pix_mp.colorspace = V4L2_COLORSPACE_REC709;
        fmt.fmt.pix_mp.ycbcr_enc = V4L2_YCBCR_ENC_709;
        fmt.fmt.pix_mp.quantization = V4L2_QUANTIZATION_LIM_RANGE;
        fmt.fmt.pix_mp.xfer_func = V4L2_XFER_FUNC_709;

        if (ioctl(video_dev_fd, VIDIOC_S_FMT, &fmt) < 0)
        {
            log_error("Set format fail: %s", strerror(errno));
            usleep(100000); // Sleep for 100 milliseconds
            close(video_dev_fd);
            continue;
        }

        width = fmt.fmt.pix_mp.width;
        height = fmt.fmt.pix_mp.height;

        uint32_t capture_bytesperline = fmt.fmt.pix_mp.plane_fmt[0].bytesperline;
        uint32_t capture_sizeimage = fmt.fmt.pix_mp.plane_fmt[0].sizeimage;
        uint32_t capture_vir_width = get_vir_width_from_bytesperline(width, capture_bytesperline);
        uint32_t capture_vir_height = get_vir_height_from_sizeimage(height, capture_bytesperline, capture_sizeimage);

        if ((RK_U64)capture_sizeimage > CAPTURE_BUFFER_CAPACITY)
        {
            log_warn("video format %ux%u requires %u capture bytes; maximum is %llu",
                     width, height, capture_sizeimage,
                     (unsigned long long)CAPTURE_BUFFER_CAPACITY);
            report_capture_out_of_range(width, height);
            close(video_dev_fd);
            continue;
        }

        struct v4l2_buffer buf;
        struct buffer buffers[3] = {};

        struct v4l2_requestbuffers req;
        memset(&req, 0, sizeof(req));
        req.count = input_buffer_count;
        req.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
        req.memory = V4L2_MEMORY_DMABUF;

        if (ioctl(video_dev_fd, VIDIOC_REQBUFS, &req) < 0)
        {
            log_error("VIDIOC_REQBUFS failed: %s", strerror(errno));
            close(video_dev_fd);
            goto stream_thread_exit;
        }
        log_info("VIDIOC_REQBUFS successful");

        log_info("allocated buffers");

        for (int i = 0; i < input_buffer_count; i++)
        {
            struct v4l2_plane *planes_buffer = &buffers[i].plane_buffer;
            memset(planes_buffer, 0, sizeof(struct v4l2_plane));

            memset(&buf, 0, sizeof(buf));
            buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
            buf.memory = V4L2_MEMORY_DMABUF;
            buf.m.planes = planes_buffer;
            buf.length = 1;
            buf.index = i;

            if (-1 == ioctl(video_dev_fd, VIDIOC_QUERYBUF, &buf))
            {
                log_error("VIDIOC_QUERYBUF failed: %s", strerror(errno));
                cleanup_capture_setup(video_dev_fd, buffers);
                goto stream_thread_exit;
            }
            log_info("VIDIOC_QUERYBUF successful for buffer %d", i);

            log_info("plane: length = %d", planes_buffer->length);
            log_info("plane: offset = %d", planes_buffer->m.mem_offset);

            MB_BLK blk = RK_MPI_MB_GetMB(memPool, (planes_buffer)->length, RK_TRUE);
            if (blk == NULL)
            {
                log_error("get mb blk failed!");
                cleanup_capture_setup(video_dev_fd, buffers);
                goto stream_thread_exit;
            }
            log_info("Got memory block for buffer %d", i);

            buffers[i].mb_blk = blk;

            RK_S32 buf_fd = (RK_MPI_MB_Handle2Fd(blk));
            if (buf_fd < 0)
            {
                log_error("RK_MPI_MB_Handle2Fd failed!");
                cleanup_capture_setup(video_dev_fd, buffers);
                goto stream_thread_exit;
            }
            log_info("Converted memory block to file descriptor for buffer %d", i);
            planes_buffer->m.fd = buf_fd;
        }

        bool capture_out_of_range = false;
        for (int i = 0; i < input_buffer_count; ++i)
        {
            struct v4l2_buffer buf;
            memset(&buf, 0, sizeof(buf));
            buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
            buf.memory = V4L2_MEMORY_DMABUF;
            buf.length = 1;
            buf.index = i;
            buf.m.planes = &buffers[i].plane_buffer;
            if (ioctl(video_dev_fd, VIDIOC_QBUF, &buf) < 0)
            {
                int qbuf_errno = errno;
                log_error("VIDIOC_QBUF failed: %s", strerror(qbuf_errno));
                if (qbuf_errno == EFAULT)
                {
                    report_capture_out_of_range(width, height);
                }
                cleanup_capture_setup(video_dev_fd, buffers);
                if (qbuf_errno == EFAULT)
                {
                    capture_out_of_range = true;
                    break;
                }
                goto stream_thread_exit;
            }
            log_info("VIDIOC_QBUF successful for buffer %d", i);
        }

        if (capture_out_of_range)
        {
            continue;
        }

        if (ioctl(video_dev_fd, VIDIOC_STREAMON, &type) < 0)
        {
            log_error("VIDIOC_STREAMON failed: %s", strerror(errno));
            cleanup_capture_setup(video_dev_fd, buffers);
            goto stream_thread_exit;
        }

        struct v4l2_plane tmp_plane;

        RK_S32 ret = venc_start(fps, width, height, capture_vir_width, capture_vir_height);
        if (ret != RK_SUCCESS)
        {
            log_error("Set VENC parameters failed with %#x", ret);
            goto cleanup;
        }

        fd_set fds;
        struct timeval tv;
        int r;
        uint32_t num = 0;
        VIDEO_FRAME_INFO_S stFrame;



        while (streaming_flag)
        {
            FD_ZERO(&fds);
            FD_SET(video_dev_fd, &fds);
            tv.tv_sec = 1;
            tv.tv_usec = 0;

            r = select(video_dev_fd + 1, &fds, NULL, NULL, &tv);
            if (r == 0)
            {
                log_info("select timeout");
                ensure_sleep_mode_disabled();
                break;
            }
            if (r == -1)
            {
                if (errno == EINTR)
                {
                    continue;
                }
                log_error("select in video streaming");
                break;
            }
            memset(&buf, 0, sizeof(buf));
            memset(&tmp_plane, 0, sizeof(tmp_plane));
            buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
            buf.memory = V4L2_MEMORY_DMABUF;
            buf.m.planes = &tmp_plane;
            buf.length = 1;
            if (ioctl(video_dev_fd, VIDIOC_DQBUF, &buf) < 0)
            {
                log_error("VIDIOC_DQBUF failed: %s", strerror(errno));
                break;
            }
            log_trace("got frame, bytesused = %d", tmp_plane.bytesused);
            memset(&stFrame, 0, sizeof(VIDEO_FRAME_INFO_S));
            MB_BLK blk = RK_NULL;
            blk = RK_MPI_MMZ_Fd2Handle(tmp_plane.m.fd);
            assert(blk != RK_NULL);
            stFrame.stVFrame.pMbBlk = blk;
            stFrame.stVFrame.u32Width = width;
            stFrame.stVFrame.u32Height = height;
            
            // Virtual width/height must match the actual V4L2 capture buffer
            // stride, not the encoder's internal alignment.
            stFrame.stVFrame.u32VirWidth = capture_vir_width;
            stFrame.stVFrame.u32VirHeight = capture_vir_height;
            
            stFrame.stVFrame.u32TimeRef = num; // frame number
            if (atomic_exchange(&idr_requested, false)) {
                // The bundled RK3566 Rockit rejects bInstant=RK_TRUE
                // (0xa0048008). Its venc_force_idr example uses RK_FALSE.
                RK_S32 rc = RK_MPI_VENC_RequestIDR(VENC_CHANNEL, RK_FALSE);
                if (rc != RK_SUCCESS) log_warn("RequestIDR failed: %x", rc);
            }
            stFrame.stVFrame.u64PTS = get_us();
            remember_capture(&buf, stFrame.stVFrame.u64PTS);
            stFrame.stVFrame.enPixelFormat = RK_PIXEL_FORMAT;
            stFrame.stVFrame.u32FrameFlag |= 0;
            stFrame.stVFrame.enCompressMode = COMPRESS_MODE_NONE;
            bool retried = false;
        retry_send_frame:
            if (RK_MPI_VENC_SendFrame(VENC_CHANNEL, &stFrame, 2000) != RK_SUCCESS)
            {
                if (retried == true)
                {
                    log_error("RK_MPI_VENC_SendFrame retry failed");
                }
                else
                {
                    log_error("RK_MPI_VENC_SendFrame failed,retrying");
                    retried = true;
                    usleep(1000llu);
                    goto retry_send_frame;
                }
            }

            num++;

            if (ioctl(video_dev_fd, VIDIOC_QBUF, &buf) < 0)
                log_error("failure VIDIOC_QBUF: %s", strerror(errno));
        }
    cleanup:
        log_info("cleaning up video capture device %s", VIDEO_DEV);
        if (ioctl(video_dev_fd, VIDIOC_STREAMOFF, &type) < 0)
        {
            log_error("VIDIOC_STREAMOFF failed: %s", strerror(errno));
        }

        // Explicitly free V4L2 buffer queue
        struct v4l2_requestbuffers req_free;
        memset(&req_free, 0, sizeof(req_free));
        req_free.count = 0;
        req_free.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
        req_free.memory = V4L2_MEMORY_DMABUF;

        if (ioctl(video_dev_fd, VIDIOC_REQBUFS, &req_free) < 0)
        {
            log_error("Failed to free V4L2 buffers: %s", strerror(errno));
        }

        venc_stop();

        for (int i = 0; i < input_buffer_count; i++)
        {
            if (buffers[i].mb_blk != NULL)
            {
                RK_MPI_MB_ReleaseMB((buffers + i)->mb_blk);
            }
        }

        log_info("closing video capture device %s", VIDEO_DEV);
        close(video_dev_fd);
    }

stream_thread_exit:
    log_info("video stream thread exiting");

    set_streaming_stopped(true);

    return NULL;
}

void video_shutdown()
{
    if (should_exit == true)
    {
        log_info("shutting down in progress already");
        return;
    }
    video_stop_streaming();

    should_exit = true;
    if (sub_dev_fd > 0)
    {
        shutdown(sub_dev_fd, SHUT_RDWR);
        log_info("Closed sub_dev_fd");
    }

    if (memPool != MB_INVALID_POOLID)
    {
        RK_MPI_MB_DestroyPool(memPool);
    }
    log_info("Destroyed memory pool");
}

static void start_streaming_locked(void)
{
    log_info("starting video streaming");
    if (streaming_thread != NULL)
    {
        log_warn("video streaming already started");
        return;
    }

    pthread_t *new_thread = malloc(sizeof(pthread_t));
    if (new_thread == NULL)
    {
        log_error("Failed to allocate memory for streaming thread");
        return;
    }

    set_streaming_flag(true);
    int result = pthread_create(new_thread, NULL, run_video_stream, NULL);
    if (result != 0)
    {
        log_error("Failed to create streaming thread: %s", strerror(result));
        set_streaming_flag(false);
        free(new_thread);
        return;
    }

    // Only set streaming_thread after successful creation
    streaming_thread = new_thread;
}

static void stop_streaming_locked(void)
{
    if (streaming_thread == NULL) {
        log_info("video streaming already stopped");
        return;
    }

    log_info("stopping video streaming");
    set_streaming_flag(false);

    log_info("waiting for video streaming thread to exit");

    pthread_join(*streaming_thread, NULL);
    free(streaming_thread);
    streaming_thread = NULL;

    log_info("video streaming stopped");
}

uint8_t video_get_streaming_status() {
    // streaming flag can be false when stopping streaming
    if (streaming_flag) return 1;
    if (!streaming_stopped) return 2;
    return 0;
}

// Serialize HDMI format changes with the Go control path. Joining the
// previous capture thread is the barrier; no fixed delay is required.
void video_start_streaming(void)
{
    pthread_mutex_lock(&lifecycle_mutex);
    start_streaming_locked();
    pthread_mutex_unlock(&lifecycle_mutex);
}

void video_stop_streaming(void)
{
    pthread_mutex_lock(&lifecycle_mutex);
    stop_streaming_locked();
    pthread_mutex_unlock(&lifecycle_mutex);
}

static void video_restart_streaming(void)
{
    pthread_mutex_lock(&lifecycle_mutex);
    if (streaming_thread != NULL) {
        stop_streaming_locked();
        start_streaming_locked();
    }
    pthread_mutex_unlock(&lifecycle_mutex);
}

void *run_detect_format(void *arg)
{
    struct v4l2_event_subscription sub;
    struct v4l2_event ev;
    struct v4l2_dv_timings dv_timings;

    memset(&sub, 0, sizeof(sub));
    sub.type = V4L2_EVENT_SOURCE_CHANGE;
    if (ioctl(sub_dev_fd, VIDIOC_SUBSCRIBE_EVENT, &sub) == -1)
    {
        log_error("cannot subscribe to event");
        goto exit;
    }

    while (!should_exit)
    {
        ensure_sleep_mode_disabled();

        memset(&dv_timings, 0, sizeof(dv_timings));
        if (ioctl(sub_dev_fd, VIDIOC_QUERY_DV_TIMINGS, &dv_timings) != 0)
        {
            detected_signal = false;
            if (errno == ENOLINK)
            {
                // No timings could be detected because no signal was found.
                log_info("HDMI status: no signal");
                video_report_format(false, "no_signal", 0, 0, 0);
            }
            else if (errno == ENOLCK)
            {
                // The signal was unstable and the hardware could not lock on to it.
                log_info("HDMI status: no lock");
                video_report_format(false, "no_lock", 0, 0, 0);
            }
            else if (errno == ERANGE)
            {
                // Timings were found, but they are out of range of the hardware capabilities.
                log_warn("HDMI status: out of range");
                video_report_format(false, "out_of_range", 0, 0, 0);
            }
            else
            {
                log_error("error VIDIOC_QUERY_DV_TIMINGS: %s", strerror(errno));
                sleep(1);
                continue;
            }
        }
        else
        {
            log_info("Active width: %d", dv_timings.bt.width);
            log_info("Active height: %d", dv_timings.bt.height);
            double frames_per_second = hdmi_frame_rate(&dv_timings.bt);
            uint32_t fps = venc_nominal_fps(frames_per_second);
            log_info("HDMI %.3f fps, VENC nominal %u fps", frames_per_second, fps);

            bool should_restart = !detected_signal || dv_timings.bt.width != detected_width ||
                                  dv_timings.bt.height != detected_height || fps != detected_fps;
            detected_width = dv_timings.bt.width;
            detected_height = dv_timings.bt.height;
            detected_fps = fps;
            detected_signal = true;
            video_report_format(true, NULL, detected_width, detected_height, frames_per_second);

            if (should_restart) {
                log_info("restarting video streaming due to format change");
                video_restart_streaming();
            }
        }

        memset(&ev, 0, sizeof(ev));
        if (ioctl(sub_dev_fd, VIDIOC_DQEVENT, &ev) != 0)
        {
            log_error("failed to VIDIOC_DQEVENT: %s", strerror(errno));
            break;
        }
        log_info("New event of type %u", ev.type);
        if (ev.type != V4L2_EVENT_SOURCE_CHANGE)
        {
            continue;
        }
        log_info("source change detected!");
    }
exit:
    close(sub_dev_fd);
    return NULL;
}


int video_set_rate_control(float factor, bool cbr, int32_t gop, int32_t max_reencode)
{
    if (max_reencode < 0 || max_reencode > 3 || !(factor >= 1000 && factor <= 20000) ||
        (gop != 30 && gop != 60 && gop != 120 && gop != 300)) {
        return -1;
    }
    pthread_mutex_lock(&lifecycle_mutex);
    if (bitrate_kbps != factor || use_cbr != cbr || gop_frames != (RK_U32)gop ||
        reencode_limit != max_reencode) {
        bool restart = streaming_thread != NULL;
        if (restart) stop_streaming_locked();
        bitrate_kbps = factor;
        use_cbr = cbr;
        gop_frames = (RK_U32)gop;
        reencode_limit = max_reencode;
        if (restart) start_streaming_locked();
    }
    pthread_mutex_unlock(&lifecycle_mutex);
    return 0;
}

float video_get_quality_factor() {
    return bitrate_kbps;
}

void video_set_encoder(int32_t encoder) {
    fprintf(stderr, "[NATIVE] video_set_encoder called with value: %d\n", encoder);
    log_info("video_set_encoder called with value: %d", encoder);
    
    // Validate encoder value
    if (encoder != 0 && encoder != 1) {
        fprintf(stderr, "[NATIVE] Invalid encoder: %d, must be 0 (H.264) or 1 (H.265)\n", encoder);
        log_error("Invalid encoder: %d, must be 0 (H.264) or 1 (H.265)", encoder);
        return;
    }
    
    pthread_mutex_lock(&lifecycle_mutex);
    if (rk_encoder != encoder) {
        bool restart = streaming_thread != NULL;
        if (restart) stop_streaming_locked();
        rk_encoder = encoder;
        if (restart) start_streaming_locked();
    }
    pthread_mutex_unlock(&lifecycle_mutex);
}

int32_t video_get_encoder() {
    return rk_encoder;
}
