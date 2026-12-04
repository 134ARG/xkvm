#include "themes.h"

#include <pthread.h>
#include <stdint.h>
#include <string.h>

#include "font_3x5.h"
#include "remote.h"
#include "vfd.h"
#include "xkvm_vfd.h"

static pthread_mutex_t trends_lock = PTHREAD_MUTEX_INITIALIZER;
static xkvm_vfd_smart_trend_t latest_trends[4];

// CP, RM, GP, TC, TG, TX, RX in the numeric theme's rotated 7x5 layout.
static const uint8_t trend_labels[7][GRID_SIZE] = {
    {0x76, 0x45, 0x46, 0x44, 0x74},
    {0x65, 0x57, 0x67, 0x55, 0x55},
    {0x76, 0x45, 0x56, 0x54, 0x74},
    {0x77, 0x24, 0x24, 0x24, 0x27},
    {0x77, 0x24, 0x25, 0x25, 0x27},
    {0x75, 0x25, 0x22, 0x25, 0x25},
    {0x65, 0x55, 0x62, 0x55, 0x55},
};

void xkvm_vfd_update_smart_trends(const xkvm_vfd_smart_trend_t* trends) {
    pthread_mutex_lock(&trends_lock);
    memcpy(latest_trends, trends, sizeof(latest_trends));
    pthread_mutex_unlock(&trends_lock);
}

static void smart_draw_number(int cell, int metric, double value) {
    static const uint8_t glyph_h[GRID_SIZE] = {0x5, 0x5, 0x7, 0x5, 0x5};
    static const uint8_t glyph_i[GRID_SIZE] = {0x7, 0x2, 0x2, 0x2, 0x7};
    const uint8_t* left;
    const uint8_t* right;
    bool network = metric == 5 || metric == 6;
    if (network) value /= 1000000.0; // Decimal MB/s, as in the numeric theme.
    if (value >= 99.5) {
        left = glyph_h;
        right = glyph_i;
    } else if (network && value < 0.95) {
        left = font_3x5_dot;
        right = font_3x5_hex[(int)(value * 10 + 0.5)];
    } else {
        int number = (int)(value + 0.5);
        left = font_3x5_hex[number / 10];
        right = font_3x5_hex[number % 10];
    }
    for (int y = 0; y < GRID_SIZE; y++)
        vram[cell][y] = (uint8_t)((left[y] << 4) | right[y]);
}

static void smart_monitor(bool numeric) {
    memset(vram, 0, sizeof(vram));
    if (!is_remote_connected()) {
        // NO / DA / TA, upright on the vertically mounted module.
        static const uint8_t offline[3][GRID_SIZE] = {
            {0x57, 0x75, 0x75, 0x75, 0x57},
            {0x67, 0x55, 0x57, 0x55, 0x65},
            {0x77, 0x25, 0x27, 0x25, 0x25},
        };
        memcpy(vram[2], offline[0], GRID_SIZE);
        memcpy(vram[3], offline[1], GRID_SIZE);
        memcpy(vram[4], offline[2], GRID_SIZE);
    } else {
        xkvm_vfd_smart_trend_t trends[4];
        pthread_mutex_lock(&trends_lock);
        memcpy(trends, latest_trends, sizeof(trends));
        pthread_mutex_unlock(&trends_lock);
        for (int slot = 0; slot < 4; slot++) {
            int metric = trends[slot].metric;
            if (metric < 0 || metric >= 7) {
                vram[slot * 2][2] = 0x77; // -- for an unavailable sample.
                continue;
            }
            memcpy(vram[slot * 2], trend_labels[metric], GRID_SIZE);
            if (numeric) {
                smart_draw_number(slot * 2 + 1, metric, trends[slot].value);
                continue;
            }
            for (int x = 0; x < 7; x++) {
                int height = trends[slot].levels[x];
                if (height > 5) height = 5;
                for (int y = 5 - height; y < 5; y++)
                    vram[slot * 2 + 1][y] |= (uint8_t)(1u << (6 - x));
            }
        }
    }
    vfd_update_all_vram();
    vfd_display_all_vram();
}

void smart_trends_monitor(void) {
    smart_monitor(false);
}

void smart_numeric_monitor(void) {
    smart_monitor(true);
}
