#include "numeric_roll.h"

#include <string.h>

#include "font_3x5.h"
#include "vfd.h"

#define NUMERIC_ROLL_FRAMES 5

static const uint8_t* symbol_glyph(int symbol) {
    switch (symbol) {
        case FONT_3X5_SYMBOL_DOT: return font_3x5_dot;
        case FONT_3X5_SYMBOL_H: return font_3x5_h;
        case FONT_3X5_SYMBOL_I: return font_3x5_i;
        default:
            if (symbol < 0 || symbol > 15) symbol = 0;
            return font_3x5_hex[symbol];
    }
}

// Hexadecimal order also preserves decimal order; fractions sort below 01.
static int symbol_rank(const int symbols[2]) {
    if (symbols[0] == FONT_3X5_SYMBOL_DOT) return symbols[1];
    return (symbols[0] * 16 + symbols[1]) * 10;
}

void numeric_roll_reset(numeric_roll_state_t* state, const int symbols[2]) {
    *state = (numeric_roll_state_t){
        .initialized = true,
        .digits = {symbols[0], symbols[1]},
    };
}

void numeric_roll_update(numeric_roll_state_t* state, const int symbols[2],
                         int direction_hint) {
    if (!state->initialized) {
        numeric_roll_reset(state, symbols);
        return;
    }
    for (int i = 0; i < 2; i++) {
        if (state->directions[i] == 0) continue;
        if (++state->frames[i] >= NUMERIC_ROLL_FRAMES) {
            state->digits[i] = state->next_digits[i];
            state->directions[i] = 0;
            state->frames[i] = 0;
        }
    }
    int direction = direction_hint;
    if (direction == 0)
        direction = symbol_rank(symbols) >= symbol_rank(state->digits) ? 1 : -1;
    for (int i = 0; i < 2; i++) {
        if (state->directions[i] == 0 && state->digits[i] != symbols[i]) {
            state->next_digits[i] = symbols[i];
            state->directions[i] = direction;
            state->frames[i] = 1;
        }
    }
}

static void draw_symbol(int cell, int digit, int symbol, int y_offset) {
    const uint8_t* glyph = symbol_glyph(symbol);
    for (int y = 0; y < FONT_3X5_HEIGHT; y++) {
        int row = y + y_offset;
        if (row >= 0 && row < GRID_SIZE)
            vram[cell][row] |= (uint8_t)(glyph[y] << (digit == 0 ? 4 : 0));
    }
}

void numeric_roll_render(int cell, const numeric_roll_state_t* state) {
    memset(vram[cell], 0, GRID_SIZE);
    for (int i = 0; i < 2; i++) {
        int direction = state->directions[i];
        int frame = state->frames[i];
        if (direction == 0) {
            draw_symbol(cell, i, state->digits[i], 0);
        } else {
            draw_symbol(cell, i, state->digits[i], -direction * frame);
            draw_symbol(cell, i, state->next_digits[i],
                         direction * (FONT_3X5_HEIGHT - frame));
        }
    }
}
