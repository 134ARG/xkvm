#include "vfd.h"

#include <stdbool.h>
#include <stdatomic.h>
#include <stdint.h>
#include <string.h>

#include "spi.h"

// -----------------------
// VFD data
// -----------------------

const uint8_t util_bars[COL_SIZE] = {
    0x00, 0x40, 0x60, 0x70, 0x78, 0x7c, 0x7e, 0x7f,
};

uint8_t get_util_bar(uint8_t idx) { return util_bars[idx]; }

uint8_t vram[NUM_GRID][GRID_SIZE] = {0};

static uint8_t vram_shadow[NUM_GRID][GRID_SIZE];
static bool shadow_init = false;
static uint8_t dc_shadow[NUM_GRID];
static bool dc_shadow_valid[NUM_GRID] = {false};

uint8_t* flatten_vram(void) { return (uint8_t*)vram; }

// Partial fill: index 0..7 = how many rows lit from bottom
const uint8_t partial_col_down[8] = {
    0x00, 0x01, 0x03, 0x07, 0x0f, 0x1f, 0x3f, 0x7f,
};

// Partial fill growing from bottom of display (bit 6) upward
// bit 6 = bottom row on screen, bit 0 = top row
const uint8_t partial_col_up[8] = {
    0x00, 0x40, 0x60, 0x70, 0x78, 0x7c, 0x7e, 0x7f,
};

// -----------------------
// vfd low level
// -----------------------

bool vfd_write_dc(uint8_t begin_idx, const uint8_t* addrs, uint8_t len) {
    if (len == 0) {
        return true;
    }

    if (begin_idx > MAX_IDX) {
        begin_idx = MAX_IDX;
    }

    if (len > NUM_GRID - begin_idx) {
        len = NUM_GRID - begin_idx;
    }

    int first = -1;
    int last = -1;
    for (int i = 0; i < len; i++) {
        uint8_t idx = begin_idx + i;
        if (!dc_shadow_valid[idx] || dc_shadow[idx] != addrs[i]) {
            if (first < 0) first = i;
            last = i;
        }
    }

    // spi_write() owns recovery, so a pending failure must bypass the cache.
    if (spi_get_fail_count() > 0) {
        first = 0;
        last = len - 1;
    }

    if (first < 0) {
        return true;
    }

    uint8_t write_len = (uint8_t)(last - first + 1);
    uint8_t buffer[NUM_GRID + 1];
    buffer[0] = DC_ADDR_START + begin_idx + first;
    memcpy(&buffer[1], &addrs[first], write_len);

    bool ret = spi_write(write_len + 1, buffer);
    if (ret) {
        for (int i = first; i <= last; i++) {
            uint8_t idx = begin_idx + i;
            dc_shadow[idx] = addrs[i];
            dc_shadow_valid[idx] = true;
        }
    }
    return ret;
}

bool vfd_direct_write_vram(uint8_t begin_idx, uint8_t* ram_grid,
                           uint8_t num_grid) {
    if (begin_idx > MAX_IDX) {
        begin_idx = MAX_IDX;
    }

    if (num_grid + begin_idx > NUM_GRID) {
        num_grid = NUM_GRID - begin_idx;
    }

    int len = GRID_SIZE * num_grid;
    uint8_t buffer[GRID_SIZE * NUM_GRID + 10];
    buffer[0] = CG_ADDR_START + begin_idx;
    memcpy(&buffer[1], ram_grid, len);

    bool ret = spi_write(len + 1, buffer);
    return ret;
}

// -----------------------
// vfd high level
// -----------------------

bool vfd_update_all_vram(void) {
    if (!shadow_init) {
        bool ret = vfd_direct_write_vram(0, (uint8_t*)vram, NUM_GRID);
        if (ret) {
            memcpy(vram_shadow, vram, sizeof(vram));
            shadow_init = true;
        }
        return ret;
    }

    int first = -1;
    int last = -1;
    for (int grid = 0; grid < NUM_GRID; grid++) {
        if (memcmp(vram[grid], vram_shadow[grid], GRID_SIZE) != 0) {
            if (first < 0) first = grid;
            last = grid;
        }
    }

    if (first < 0)
        return true;

    int count = last - first + 1;
    bool ret = vfd_direct_write_vram(first, vram[first], count);
    if (ret)
        memcpy(vram_shadow[first], vram[first], GRID_SIZE * count);
    return ret;
}

bool vfd_display_at(uint8_t idx, uint8_t vram_addr) {
    return vfd_write_dc(idx, &vram_addr, 1);
}

bool vfd_display_all_vram(void) {
    return vfd_write_dc(0, (uint8_t[]){0, 1, 2, 3, 4, 5, 6, 7}, 8);
}

bool vfd_display_string(uint8_t idx, const char* str) {
    size_t len = strlen(str);
    return vfd_write_dc(idx, (uint8_t*)str, len);
}

// -----------------------
// VFD init sequence
// -----------------------

// The control thread only publishes a target. The renderer owns SPI and
// tracks the last successful write, including during SPI recovery.
static atomic_uchar target_brightness = 0x3f;
static uint8_t applied_brightness;

void vfd_set_brightness(uint8_t level) {
    if (level >= 1 && level <= 240)
        atomic_store_explicit(&target_brightness, level, memory_order_relaxed);
}

void vfd_apply_brightness(void) {
    uint8_t level = atomic_load_explicit(&target_brightness, memory_order_relaxed);
    if (level == applied_brightness)
        return;

    uint8_t command[] = {0xe4, level};
    applied_brightness = spi_write(sizeof(command), command) ? level : 0;
}

void vfd_init(void) {
    shadow_init = false;
    memset(dc_shadow_valid, 0, sizeof(dc_shadow_valid));

    uint8_t dim[] = {0xe0, 0x07};
    uint8_t show[] = {0xe8};
    spi_write(sizeof(dim), dim);
    applied_brightness = 0;
    vfd_apply_brightness();
    spi_write(sizeof(show), show);
}
