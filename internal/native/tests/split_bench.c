// Real HDMI, local encoding only. Two independent bitstreams, never one
// half-written 1080p input. Release the output before resubmitting each slot.
#define _GNU_SOURCE
#include "crop_common.h"
#include "venc_bench_common.h"
#include <rk_mpi_mmz.h>

enum { SKIP = 45, RECORD = 240, TOTAL = SKIP + RECORD };
typedef struct {
    uint64_t sof, dq, sent, returned, encoded;
    unsigned seq, bytes, frame_end;
} timing;
typedef struct {
    path_t *path;
    int channel;
    MB_BLK blocks[BUFS];
    pthread_t thread;
    timing samples[TOTAL];
} lane;

static lane bottom = {.path = &mp, .channel = 0}, upper = {.path = &sp, .channel = 1};

static void prepare(lane *l, unsigned kbps)
{
    path_t *p = l->path;
    require(p->stride == WIDTH * 2, "unexpected UYVY stride");
    configure_channel(l->channel, true, 0, p->rows, kbps);
    for (int i = 0; i < BUFS; i++) {
        CHECK(RK_MPI_MMZ_Alloc(&l->blocks[i], WIDTH * 1088 * 2, RK_MMZ_ALLOC_UNCACHEABLE));
        p->dma_fd[i] = RK_MPI_MMZ_Handle2Fd(l->blocks[i]);
        require(p->dma_fd[i] >= 0, "MMZ fd");
    }
    allocate(p, V4L2_MEMORY_DMABUF);
}

static void *encode(void *arg)
{
    in_worker = true;
    lane *l = arg;
    path_t *p = l->path;
    VIDEO_FRAME_INFO_S in = {0};
    in.stVFrame.u32Width = in.stVFrame.u32VirWidth = WIDTH;
    in.stVFrame.u32Height = in.stVFrame.u32VirHeight = p->rows;
    in.stVFrame.enPixelFormat = RK_FMT_YUV422_UYVY;
    in.stVFrame.enCompressMode = COMPRESS_MODE_NONE;
    for (int i = 0; i < TOTAL; i++) {
        struct pollfd fd = {.fd = p->fd, .events = POLLIN};
        require(poll(&fd, 1, 1200) == 1 && (fd.revents & POLLIN), "capture timeout");
        dequeue(p);
        in.stVFrame.pMbBlk = l->blocks[p->index];
        in.stVFrame.u64PTS = p->sof;
        in.stVFrame.u32TimeRef = p->seq;
        timing *t = &l->samples[i];
        t->seq = p->seq;
        t->sof = p->sof;
        t->dq = p->dq;
        t->sent = now_us();
        int rc = RK_MPI_VENC_SendFrame(l->channel, &in, 1000);
        t->returned = now_us();
        require(!rc, "SendFrame");
        VENC_PACK_S pack = {0};
        VENC_STREAM_S out = {.pstPack = &pack, .u32PackCount = 1};
        rc = RK_MPI_VENC_GetStream(l->channel, &out, 1000);
        t->encoded = now_us();
        require(!rc, "GetStream");
        t->bytes = pack.u32Len;
        t->frame_end = !!pack.bFrameEnd;
        bool valid = pack.u64PTS == t->sof && t->bytes > 0;
        require(!RK_MPI_VENC_ReleaseStream(l->channel, &out), "ReleaseStream");
        require(valid, "invalid frame PTS, or length");
        enqueue(p, p->index);
    }
    return NULL;
}

static void report(FILE *csv, lane *l)
{
    for (int i = 0; i < TOTAL; i++) {
        timing t = l->samples[i];
        fprintf(csv, "%d,%u,%u,%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%" PRIu64 ",%u,%u\n", i,
                l->path->rows, t.seq, t.sof, t.dq, t.sent, t.returned, t.encoded, t.bytes, t.frame_end);
    }
}

int main(int argc, char **argv)
{
    if (argc != 2 || (strcmp(argv[1], "full") && strcmp(argv[1], "split")))
        return 2;
    const bool split = !strcmp(argv[1], "split");
    FILE *csv = fdopen(3, "w");
    if (!csv)
        return 2;
    init_capture();
    verify(&mp, 0, HEIGHT);
    CHECK(RK_MPI_SYS_Init());
    if (split) {
        set_crop(&mp, SPLIT, HEIGHT - SPLIT);
        set_crop(&sp, 0, SPLIT);
    }
    lane *lanes[] = {&bottom, &upper};
    int n = split ? 2 : 1;
    for (int i = 0; i < n; i++)
        prepare(lanes[i], split ? (i ? 3000 : 2000) : 5000);
    for (int i = 0; i < n; i++) {
        path_t *p = lanes[i]->path;
        call(p, VIDIOC_STREAMON, &type, "STREAMON");
        p->running = true;
    }
    int launched = 0;
    for (; launched < n; launched++)
        if (pthread_create(&lanes[launched]->thread, NULL, encode, lanes[launched]))
            break;
    bool ok = launched == n;
    for (int i = 0; i < launched; i++) {
        void *result = NULL;
        if (pthread_join(lanes[i]->thread, &result) || result)
            ok = false;
    }
    fprintf(stderr, "%s: clock=%d temp=%d\n", argv[1], read_number(devfreq), read_number(thermal));
    status(n);
    require(restore(), "restore capture");
    for (int i = 0; i < n; i++) {
        lane *l = lanes[i];
        CHECK(RK_MPI_VENC_StopRecvFrame(l->channel));
        CHECK(RK_MPI_VENC_DestroyChn(l->channel));
        for (int j = 0; j < BUFS; j++)
            CHECK(RK_MPI_MMZ_Free(l->blocks[j]));
    }
    CHECK(RK_MPI_SYS_Exit());
    require(ok, "encoding incomplete");
    status(0);
    fprintf(csv, "i,rows,seq,sof_us,dq_us,sent_us,returned_us,encoded_us,bytes,frame_end\n");
    for (int i = 0; i < n; i++)
        report(csv, lanes[i]);
    return fclose(csv) ? 1 : 0;
}
