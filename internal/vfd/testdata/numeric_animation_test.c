// Run from the repository root:
// cc -std=gnu11 -Wall -Wextra -Werror -pthread -Iinternal/vfd
//    internal/vfd/testdata/numeric_animation_test.c internal/vfd/numeric_roll.c
//    -o /tmp/xkvm-vfd-animation-test

#include <assert.h>
#include <stdio.h>
#include <string.h>

#include "numeric_roll.h"
#include "remote.h"
#include "vfd.h"

uint8_t vram[NUM_GRID][GRID_SIZE];
static bool connected = true;
static metrics_snapshot_t snapshot;

bool is_remote_connected(void) { return connected; }
void get_remote_metrics_full(metrics_snapshot_t* out) { *out = snapshot; }
bool vfd_update_all_vram(void) { return true; }
bool vfd_display_all_vram(void) { return true; }
bool vfd_display_string(uint8_t cell, const char* text) {
    (void)cell;
    (void)text;
    return true;
}

#include "../theme_numeric_map.c"
#include "../theme_smart_trends.c"

static const uint8_t* expected_glyph(int symbol) {
    if (symbol == FONT_3X5_SYMBOL_DOT) return font_3x5_dot;
    if (symbol == FONT_3X5_SYMBOL_H) return font_3x5_h;
    if (symbol == FONT_3X5_SYMBOL_I) return font_3x5_i;
    return font_3x5_hex[symbol];
}

static void expect_number(int cell, int left, int right) {
    for (int y = 0; y < GRID_SIZE; y++)
        assert(vram[cell][y] == (expected_glyph(left)[y] << 4 | expected_glyph(right)[y]));
}

static void roll_to(numeric_roll_state_t* state, const int symbols[2]) {
    for (int frame = 0; frame < 5; frame++) numeric_roll_update(state, symbols, 0);
    assert(state->directions[0] == 0 && state->directions[1] == 0);
    numeric_roll_render(1, state);
    expect_number(1, symbols[0], symbols[1]);
}

static void test_shared_roll(void) {
    numeric_roll_state_t state = {0};
    int initial[2] = {4, 2}, higher[2] = {4, 8}, lower[2] = {1, 2};
    numeric_roll_update(&state, initial, 0);
    numeric_roll_render(1, &state);
    expect_number(1, 4, 2);
    numeric_roll_update(&state, higher, 0);
    assert(state.directions[0] == 0 && state.directions[1] == 1);
    assert(state.next_digits[1] == 8); // Large changes land directly on the target.
    numeric_roll_render(1, &state);
    for (int y = 0; y < GRID_SIZE; y++)
        assert((vram[1][y] & 0x70) == font_3x5_hex[4][y] << 4);
    roll_to(&state, higher);
    numeric_roll_update(&state, lower, 0);
    assert(state.directions[0] == -1 && state.directions[1] == -1);
    roll_to(&state, lower);

    int fraction[2] = {FONT_3X5_SYMBOL_DOT, 9}, integer[2] = {0, 1};
    numeric_roll_reset(&state, fraction);
    numeric_roll_update(&state, integer, 0);
    assert(state.directions[0] == 1 && state.directions[1] == 1);
    roll_to(&state, integer);
    numeric_roll_update(&state, fraction, 0);
    assert(state.directions[0] == -1 && state.directions[1] == -1);
    roll_to(&state, fraction);

    int hi[2] = {FONT_3X5_SYMBOL_H, FONT_3X5_SYMBOL_I};
    roll_to(&state, hi);
    roll_to(&state, higher);
    int hex[2] = {0, 15}, next_hex[2] = {1, 0};
    numeric_roll_reset(&state, hex);
    roll_to(&state, next_hex);

    numeric_roll_reset(&state, initial);
    numeric_roll_update(&state, higher, 0);
    for (int frame = 0; frame < 10; frame++) numeric_roll_update(&state, lower, 0);
    numeric_roll_render(1, &state);
    expect_number(1, 1, 2); // A target arriving mid-roll must eventually win.
}

static void test_legacy_theme(void) {
    snapshot = (metrics_snapshot_t){.cpu_util = 42, .ram_util = 39, .gpu_util = 70,
                                  .cpu_temp = 80, .gpu_temp = 90, .uptime_sec = 7200};
    numeric_map_monitor();
    expect_number(1, 4, 2);
    expect_number(2, 3, 9);
    expect_number(3, 7, 0);
    expect_number(4, 8, 0);
    expect_number(5, 9, 0);
    expect_number(6, FONT_3X5_SYMBOL_DOT, 0);
    assert((vram[0][1] & 0x08) && (vram[0][3] & 0x08));
    snapshot.cpu_util = 48;
    snapshot.gpu_temp = 105;
    for (int frame = 0; frame < 16; frame++) numeric_map_monitor();
    expect_number(1, 4, 8);
    expect_number(5, 9, 9); // Preserve the old theme's value formatting.
}

static void test_numeric_format(void) {
    struct { int metric; double value; int left; int right; } cases[] = {
        {0, 39, 3, 9}, {3, 80, 8, 0}, {0, 99.4, 9, 9},
        {0, 99.5, 16, 17}, {4, 105, 16, 17}, {5, 0, -1, 0},
        {5, 300000, -1, 3}, {5, 949000, -1, 9}, {5, 950000, 0, 1},
        {6, 12300000, 1, 2}, {6, 125000000, 16, 17},
    };
    for (unsigned i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        int symbols[2];
        smart_number_symbols(cases[i].metric, cases[i].value, symbols);
        assert(symbols[0] == cases[i].left && symbols[1] == cases[i].right);
    }
}

static void test_scan_and_recovery(void) {
    xkvm_vfd_smart_trend_t frame[4] = {
        {.metric = 0, .value = 42, .levels = {0, 1, 2, 3, 4, 5, 2}},
        {.metric = 1, .value = 39}, {.metric = 5, .value = 300000},
        {.metric = 6, .value = 12000000},
    };
    smart_numeric_reset();
    xkvm_vfd_update_smart_trends(frame);
    smart_numeric_monitor();
    uint8_t old[NUM_GRID][GRID_SIZE], target[2][GRID_SIZE];
    memcpy(old, vram, sizeof(old));
    memcpy(target[0], trend_labels[4], GRID_SIZE);
    for (int y = 0; y < GRID_SIZE; y++)
        target[1][y] = (uint8_t)(font_3x5_hex[7][y] << 4 | font_3x5_hex[8][y]);
    frame[0].metric = 4;
    frame[0].value = 78;
    xkvm_vfd_update_smart_trends(frame);
    for (int step = 0; step < 14; step++) {
        smart_numeric_monitor();
        int column = step / 2;
        for (int cell = 0; cell < 2; cell++) {
            for (int y = 0; y < GRID_SIZE; y++) {
                assert((vram[cell][y] & 0x80) == 0);
                for (int x = 0; x < 7; x++) {
                    uint8_t bit = (uint8_t)(1u << (6 - x));
                    uint8_t expected = x < column ? target[cell][y] : old[cell][y];
                    if (x == column) expected = 0x7f;
                    assert((vram[cell][y] & bit) == (expected & bit));
                }
            }
        }
        assert(memcmp(&vram[2], &old[2], sizeof(vram) - sizeof(target)) == 0);
        if (step == 6) {
            frame[0].value = 80;
            xkvm_vfd_update_smart_trends(frame);
        }
    }
    for (int step = 0; step < 5; step++) smart_numeric_monitor();
    assert(memcmp(vram[0], trend_labels[4], GRID_SIZE) == 0);
    expect_number(1, 8, 0);

    frame[0].metric = 0;
    frame[0].value = 31;
    xkvm_vfd_update_smart_trends(frame);
    smart_numeric_monitor();
    connected = false;
    smart_numeric_monitor();
    assert(!numeric_states[0].initialized);
    assert(vram[2][0] == 0x57 && vram[3][0] == 0x67 && vram[4][0] == 0x77);
    connected = true;
    smart_numeric_monitor();
    expect_number(1, 3, 1);
    assert(numeric_states[0].scan_frame == 14);

    frame[0].metric = -1;
    xkvm_vfd_update_smart_trends(frame);
    smart_numeric_monitor();
    assert(vram[0][2] == 0x77 && !numeric_states[0].initialized);
    for (int y = 0; y < GRID_SIZE; y++) assert(vram[1][y] == 0);
    frame[0].metric = 0;
    xkvm_vfd_update_smart_trends(frame);
    smart_numeric_monitor();
    expect_number(1, 3, 1);

    smart_trends_monitor();
    memcpy(old, vram, sizeof(old));
    smart_numeric_reset();
    smart_numeric_monitor();
    smart_trends_monitor();
    assert(memcmp(old, vram, sizeof(old)) == 0);
}

int main(void) {
    test_shared_roll();
    test_legacy_theme();
    test_numeric_format();
    test_scan_and_recovery();
    puts("Rolls, legacy formatting, scan frames, isolation and recovery passed.");
}
