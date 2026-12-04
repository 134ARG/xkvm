#include "themes.h"

#include <pthread.h>
#include <stdint.h>
#include <string.h>

#include "font_3x5.h"
#include "numeric_roll.h"
#include "remote.h"
#include "vfd.h"
#include "xkvm_vfd.h"

static pthread_mutex_t trends_lock = PTHREAD_MUTEX_INITIALIZER;
static xkvm_vfd_smart_trend_t latest_trends[4];

#define SMART_SCAN_FRAMES 14 // Seven columns, two 75 Hz frames per column.

typedef struct {
    bool initialized;
    int metric;
    numeric_roll_state_t roll;
    int scan_frame;
    uint8_t last[2][GRID_SIZE];
    uint8_t scan_from[2][GRID_SIZE];
} smart_numeric_state_t;

static smart_numeric_state_t numeric_states[4];

void smart_numeric_reset(void) {
    memset(numeric_states, 0, sizeof(numeric_states));
}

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

static void smart_number_symbols(int metric, double value, int symbols[2]) {
    bool network = metric == 5 || metric == 6;
    if (network) value /= 1000000.0; // Decimal MB/s, as in the numeric theme.
    if (value >= 99.5) {
        symbols[0] = FONT_3X5_SYMBOL_H;
        symbols[1] = FONT_3X5_SYMBOL_I;
    } else if (network && value < 0.95) {
        symbols[0] = FONT_3X5_SYMBOL_DOT;
        symbols[1] = (int)(value * 10 + 0.5);
    } else {
        int number = (int)(value + 0.5);
        symbols[0] = number / 10;
        symbols[1] = number % 10;
    }
}

static void smart_draw_number(int slot, int metric, double value) {
    smart_numeric_state_t* state = &numeric_states[slot];
    int symbols[2];
    smart_number_symbols(metric, value, symbols);
    if (!state->initialized || state->metric != metric) {
        // Capture the visible pair before resetting the new metric's digits.
        state->scan_frame = state->initialized ? 0 : SMART_SCAN_FRAMES;
        memcpy(state->scan_from, state->last, sizeof(state->scan_from));
        numeric_roll_reset(&state->roll, symbols);
        state->metric = metric;
        state->initialized = true;
    } else if (state->scan_frame >= SMART_SCAN_FRAMES) {
        numeric_roll_update(&state->roll, symbols, 0);
    }
    numeric_roll_render(slot * 2 + 1, &state->roll);

    if (state->scan_frame < SMART_SCAN_FRAMES) {
        // One beam replaces old pixels with new pixels in both cells together.
        int column = state->scan_frame++ / 2;
        uint8_t beam = (uint8_t)(1u << (6 - column));
        uint8_t old_mask = (uint8_t)(beam - 1);
        uint8_t new_mask = (uint8_t)(0x7f & ~(beam | old_mask));
        for (int cell = 0; cell < 2; cell++) {
            for (int y = 0; y < GRID_SIZE; y++) {
                uint8_t* row = &vram[slot * 2 + cell][y];
                *row = (uint8_t)((*row & new_mask) |
                                 (state->scan_from[cell][y] & old_mask) | beam);
            }
        }
    }
    memcpy(state->last, &vram[slot * 2], sizeof(state->last));
}

static void smart_monitor(bool numeric) {
    memset(vram, 0, sizeof(vram));
    if (!is_remote_connected()) {
        smart_numeric_reset();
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
                if (numeric) numeric_states[slot].initialized = false;
                vram[slot * 2][2] = 0x77; // -- for an unavailable sample.
                continue;
            }
            memcpy(vram[slot * 2], trend_labels[metric], GRID_SIZE);
            if (numeric) {
                smart_draw_number(slot, metric, trends[slot].value);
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
