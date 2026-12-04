#pragma once

#include <stdbool.h>

typedef struct {
    bool initialized;
    int digits[2];
    int next_digits[2];
    int directions[2];
    int frames[2];
} numeric_roll_state_t;

void numeric_roll_reset(numeric_roll_state_t* state, const int symbols[2]);
// Call once per render frame. A zero hint derives direction from the symbols.
void numeric_roll_update(numeric_roll_state_t* state, const int symbols[2],
                         int direction_hint);
void numeric_roll_render(int cell, const numeric_roll_state_t* state);
