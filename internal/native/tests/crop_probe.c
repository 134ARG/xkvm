// RK5-C: measure two normal V4L2 DQBUF completions from the same HDMI frame.
// Only inspect buffers between DQBUF and QBUF. Never export pixels or addresses.
#define _GNU_SOURCE
#include "crop_common.h"

enum { WARMUP = 20, COUNT = 120 };

static void pair(unsigned *skips)
{
    for (int attempt = 0; attempt < 24; attempt++) {
        struct pollfd ready[] = {{.fd = mp.held ? -1 : mp.fd, .events = POLLIN},
                                 {.fd = sp.held ? -1 : sp.fd, .events = POLLIN}};
        require(poll(ready, 2, 1200) > 0, "pair timeout");
        for (int i = 0; i < 2; i++) {
            require(!(ready[i].revents & (POLLERR | POLLHUP | POLLNVAL)), "V4L2 poll error");
            if (ready[i].revents & POLLIN)
                dequeue(i ? &sp : &mp);
        }
        if (!mp.held || !sp.held)
            continue;
        if (mp.sof == sp.sof && mp.seq == sp.seq)
            return;
        path_t *older = mp.sof < sp.sof ? &mp : &sp;
        enqueue(older, older->index);
        (*skips)++;
    }
    require(false, "could not match timestamps and sequences");
}

// Only compare paired, completed buffers. Sparse per-row probes avoid putting
// full-frame copies on the capture path. No image bytes leave the process.
static unsigned mismatch(unsigned top)
{
    const uint8_t *a = mp.ptr[mp.index], *b = sp.ptr[sp.index];
    unsigned bad = 0;
    for (unsigned y = 0; y < sp.rows; y++) {
        unsigned x = ((y * 37 + sp.seq * 53) % 120) * 32;
        if (memcmp(a + (y + top) * mp.stride + x, b + y * sp.stride + x, 32))
            bad++;
    }
    return bad;
}

static void measure(unsigned top, unsigned rows)
{
    set_crop(&sp, top, rows);
    verify(&mp, 0, CAP_HEIGHT);
    allocate(&mp, V4L2_MEMORY_MMAP);
    allocate(&sp, V4L2_MEMORY_MMAP);
    call(&mp, VIDIOC_STREAMON, &type, "STREAMON");
    mp.running = true;
    call(&sp, VIDIOC_STREAMON, &type, "STREAMON");
    sp.running = true;
    unsigned skips = 0;
    for (unsigned i = 0; i < WARMUP + COUNT; i++) {
        pair(&skips);
        if (i >= WARMUP) {
            unsigned bad = mismatch(top);
            printf("%u,%u,%u,%llu,%llu,%llu,%u,%u\n", top, rows, mp.seq, (unsigned long long)mp.sof,
                   (unsigned long long)mp.dq, (unsigned long long)sp.dq, bad, skips);
        }
        enqueue(&mp, mp.index);
        enqueue(&sp, sp.index);
        if (i == WARMUP - 1) {
            verify(&mp, 0, CAP_HEIGHT);
            verify(&sp, top, rows);
            status(2);
            skips = 0;
        }
    }
    status(2);
    require(release(&sp), "release SP");
    require(release(&mp), "release MP");
}

int main(void)
{
    init_capture();
    puts("top,rows,seq,sof_us,mp_dq_us,sp_dq_us,mismatch_rows,unpaired");
    measure(0, CAP_HEIGHT);
    measure(0, SPLIT);
    measure(SPLIT, CAP_HEIGHT - SPLIT);
    bool ok = restore();
    if (ok)
        status(0);
    return ok && !fflush(stdout) && !ferror(stdout) ? 0 : 1;
}
